package model

import (
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"sigs.k8s.io/yaml"
)

// AgentConfig holds only the connection, identity, and Shell settings needed
// by the Shell-only Agent while remaining compatible with original config.yml
// files and SX_* environment variables.
type AgentConfig struct {
	Server                string `json:"server"`
	ClientSecret          string `json:"client_secret"`
	UUID                  string `json:"uuid"`
	TLS                   bool   `json:"tls"`
	InsecureTLS           bool   `json:"insecure_tls,omitempty"`
	Debug                 bool   `json:"debug,omitempty"`
	DisableCommandExecute bool   `json:"disable_command_execute,omitempty"`
	DisableShell          bool   `json:"disable_shell,omitempty"`
	DisableNat            bool   `json:"disable_nat,omitempty"`
	CAPEM                 string `json:"ca_pem,omitempty"`

	filePath string
	saveFunc func(*AgentConfig) error
	roots    *x509.CertPool
}

// ShellDisabled reports whether interactive Shell sessions are disabled.
func (c *AgentConfig) ShellDisabled() bool {
	return c.DisableCommandExecute || c.DisableShell
}

// RootCAs returns the optional custom certificate pool loaded from ca_pem.
func (c *AgentConfig) RootCAs() *x509.CertPool {
	return c.roots
}

// Read loads config from path (if present), applies SX_* environment variable
// overrides, generates a UUID when missing, validates fields, and saves the
// file if it did not exist or if a UUID was generated.
func (c *AgentConfig) Read(path string) error {
	return c.read(path, false)
}

// ReadForInstall behaves like Read and also persists SX_* environment variable
// overrides into path so re-installing a service updates config.yml cleanly.
func (c *AgentConfig) ReadForInstall(path string) error {
	return c.read(path, true)
}

func (c *AgentConfig) read(path string, persistEnvOverrides bool) error {
	*c = AgentConfig{filePath: path}
	needSave := false

	data, err := os.ReadFile(path)
	if err == nil {
		// Non-strict unmarshal preserves compatibility with legacy config.yml
		// files containing monitoring, NAT, or auto-update fields.
		if err := yaml.Unmarshal(data, c); err != nil {
			return fmt.Errorf("parse config file %s: %w", path, err)
		}
	} else if errors.Is(err, os.ErrNotExist) {
		needSave = true
	} else {
		return fmt.Errorf("read config file %s: %w", path, err)
	}

	envApplied, err := c.applyEnv()
	if err != nil {
		return err
	}
	if persistEnvOverrides && envApplied {
		needSave = true
	}

	if strings.TrimSpace(c.UUID) == "" {
		c.UUID = uuid.NewString()
		needSave = true
	}

	if err := c.Validate(); err != nil {
		return err
	}

	if needSave {
		if err := c.Save(); err != nil {
			return err
		}
	}
	return nil
}

// ReadFromStore loads configuration from a non-file persistence backend
// (such as the Windows registry in standalone mode).
func (c *AgentConfig) ReadFromStore(data []byte, saveFunc func(*AgentConfig) error) error {
	*c = AgentConfig{saveFunc: saveFunc}
	dirty := len(data) == 0
	if len(data) != 0 {
		if err := json.Unmarshal(data, c); err != nil {
			return fmt.Errorf("decode stored config: %w", err)
		}
		c.saveFunc = saveFunc
	}
	if strings.TrimSpace(c.UUID) == "" {
		c.UUID = uuid.NewString()
		dirty = true
	}
	if err := c.Validate(); err != nil {
		return err
	}
	if dirty {
		return c.Save()
	}
	return nil
}

func (c *AgentConfig) applyEnv() (bool, error) {
	applied := false
	if v := strings.TrimSpace(os.Getenv("SX_SERVER")); v != "" {
		c.Server = v
		applied = true
	}
	if v := os.Getenv("SX_CLIENT_SECRET"); v != "" {
		c.ClientSecret = v
		applied = true
	}
	if v := strings.TrimSpace(os.Getenv("SX_UUID")); v != "" {
		c.UUID = v
		applied = true
	}
	if v := strings.TrimSpace(os.Getenv("SX_TLS")); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return false, fmt.Errorf("invalid SX_TLS %q: %w", v, err)
		}
		c.TLS = b
		applied = true
	}
	if v := strings.TrimSpace(os.Getenv("SX_INSECURE_TLS")); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return false, fmt.Errorf("invalid SX_INSECURE_TLS %q: %w", v, err)
		}
		c.InsecureTLS = b
		applied = true
	}
	if v := strings.TrimSpace(os.Getenv("SX_DEBUG")); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return false, fmt.Errorf("invalid SX_DEBUG %q: %w", v, err)
		}
		c.Debug = b
		applied = true
	}
	if v := strings.TrimSpace(os.Getenv("SX_DISABLE_COMMAND_EXECUTE")); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return false, fmt.Errorf("invalid SX_DISABLE_COMMAND_EXECUTE %q: %w", v, err)
		}
		c.DisableCommandExecute = b
		applied = true
	}
	if v := strings.TrimSpace(os.Getenv("SX_DISABLE_SHELL")); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return false, fmt.Errorf("invalid SX_DISABLE_SHELL %q: %w", v, err)
		}
		c.DisableShell = b
		applied = true
	}
	if v := strings.TrimSpace(os.Getenv("SX_DISABLE_NAT")); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return false, fmt.Errorf("invalid SX_DISABLE_NAT %q: %w", v, err)
		}
		c.DisableNat = b
		applied = true
	}
	if v := os.Getenv("SX_CA_PEM"); strings.TrimSpace(v) != "" {
		c.CAPEM = v
		applied = true
	}
	return applied, nil
}

// Validate checks required connection and identity fields and loads any custom CA.
func (c *AgentConfig) Validate() error {
	c.Server = strings.TrimSpace(c.Server)
	if c.Server == "" {
		return errors.New("server address should not be empty")
	}
	host, rawPort, err := net.SplitHostPort(c.Server)
	port, portErr := strconv.ParseUint(rawPort, 10, 16)
	if err != nil || portErr != nil || port == 0 || host == "" || strings.ContainsAny(host, "/ \\?#@\t\r\n") {
		return errors.New("server must be a hostname or IP address with a valid port")
	}
	if strings.TrimSpace(c.ClientSecret) == "" || strings.IndexFunc(c.ClientSecret, func(r rune) bool {
		return r < 33 || r > 126
	}) >= 0 {
		return errors.New("client_secret must be a nonempty printable ASCII credential")
	}
	id, err := uuid.Parse(strings.TrimSpace(c.UUID))
	if err != nil || id == uuid.Nil {
		return errors.New("uuid must be a valid nonzero UUID")
	}
	c.UUID = id.String()
	c.roots = nil
	if strings.TrimSpace(c.CAPEM) != "" {
		pool, err := x509.SystemCertPool()
		if err != nil {
			return errors.New("could not open the OS certificate store")
		}
		if !pool.AppendCertsFromPEM([]byte(c.CAPEM)) {
			return errors.New("ca_pem must contain a PEM certificate")
		}
		c.roots = pool
	}
	return nil
}

// Save writes the configuration to its persistence backend or YAML file (0600).
func (c *AgentConfig) Save() error {
	if c.saveFunc != nil {
		return c.saveFunc(c)
	}
	data, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	dir := filepath.Dir(c.filePath)
	if err := os.MkdirAll(dir, 0750); err != nil {
		return err
	}
	if err := os.WriteFile(c.filePath, data, 0600); err != nil {
		return err
	}
	return os.Chmod(c.filePath, 0600)
}
