package model

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func testCA(t *testing.T) string {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, pub, priv)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func TestConfigReadLegacyYAMLAndEnvOverlay(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	legacy := `
server: old.example.com:5443
client_secret: legacy-secret
uuid: 56c6dfa2-85da-4b22-aecc-c64c6e0f6f31
tls: true
report_delay: 3
disable_auto_update: true
disable_nat: false
skip_connection_count: true
ip_report_period: 1800
`
	if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}

	// Empty SX_UUID must NOT wipe the existing UUID from config.yml.
	t.Setenv("SX_UUID", "")
	t.Setenv("SX_SERVER", "")
	t.Setenv("SX_CLIENT_SECRET", "")
	t.Setenv("SX_TLS", "")

	var cfg AgentConfig
	if err := cfg.Read(path); err != nil {
		t.Fatalf("Read legacy config.yml failed: %v", err)
	}
	if cfg.Server != "old.example.com:5443" || cfg.ClientSecret != "legacy-secret" || cfg.UUID != "56c6dfa2-85da-4b22-aecc-c64c6e0f6f31" || !cfg.TLS {
		t.Fatalf("unexpected legacy config: %+v", cfg)
	}

	// ReadForInstall applies SX_* overrides and persists them while keeping UUID.
	t.Setenv("SX_SERVER", "new.example.com:5443")
	t.Setenv("SX_CLIENT_SECRET", "new-secret")
	t.Setenv("SX_TLS", "false")
	t.Setenv("SX_DISABLE_COMMAND_EXECUTE", "true")

	if err := cfg.ReadForInstall(path); err != nil {
		t.Fatalf("ReadForInstall failed: %v", err)
	}
	if cfg.Server != "new.example.com:5443" || cfg.ClientSecret != "new-secret" || cfg.TLS || !cfg.ShellDisabled() {
		t.Fatalf("unexpected overridden config: %+v", cfg)
	}
	if cfg.UUID != "56c6dfa2-85da-4b22-aecc-c64c6e0f6f31" {
		t.Fatalf("expected existing UUID to be preserved, got %q", cfg.UUID)
	}

	// Reload without env vars to confirm persistence.
	t.Setenv("SX_SERVER", "")
	t.Setenv("SX_CLIENT_SECRET", "")
	t.Setenv("SX_TLS", "")
	t.Setenv("SX_DISABLE_COMMAND_EXECUTE", "")

	var reloaded AgentConfig
	if err := reloaded.Read(path); err != nil {
		t.Fatalf("reload saved config failed: %v", err)
	}
	if reloaded.Server != "new.example.com:5443" || reloaded.ClientSecret != "new-secret" || reloaded.TLS || !reloaded.ShellDisabled() || reloaded.UUID != "56c6dfa2-85da-4b22-aecc-c64c6e0f6f31" {
		t.Fatalf("reloaded config mismatch: %+v", reloaded)
	}
}

func TestConfigReadCreatesFileAndUUID(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "config.yml")

	t.Setenv("SX_SERVER", "sx.example.com:5443")
	t.Setenv("SX_CLIENT_SECRET", "secret-123")
	t.Setenv("SX_TLS", "true")
	t.Setenv("SX_UUID", "")

	var cfg AgentConfig
	if err := cfg.ReadForInstall(path); err != nil {
		t.Fatalf("ReadForInstall creating new file failed: %v", err)
	}
	if cfg.UUID == "" {
		t.Fatal("expected generated UUID")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("expected config file to exist: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 permissions, got %o", info.Mode().Perm())
	}
}

func TestConfigReadFromStoreAndCAPEM(t *testing.T) {
	var saved []byte
	ca := testCA(t)

	var cfg AgentConfig
	err := cfg.ReadFromStore([]byte(`{"server":"127.0.0.1:5443","client_secret":"abc","tls":true}`), func(c *AgentConfig) error {
		saved = []byte(c.UUID)
		return nil
	})
	if err != nil {
		t.Fatalf("ReadFromStore failed: %v", err)
	}
	if len(saved) == 0 || cfg.UUID == "" {
		t.Fatal("expected ReadFromStore to generate and save UUID")
	}

	cfg.CAPEM = ca
	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected valid CA PEM: %v", err)
	}
	if cfg.RootCAs() == nil {
		t.Fatal("expected non-nil RootCAs when ca_pem is set")
	}

	cfg.CAPEM = "not-a-pem"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected invalid CA PEM error")
	}
}
