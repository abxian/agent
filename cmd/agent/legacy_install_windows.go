//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/sys/windows/svc/mgr"
	"sigs.k8s.io/yaml"
)

// installLegacyService accepts the command used by the original Windows
// bootstrapper. The Shell Agent still runs with its normal config file.
func installLegacyService() error {
	server := strings.TrimSpace(os.Getenv("SX_SERVER"))
	secret := os.Getenv("SX_CLIENT_SECRET")
	if server == "" || secret == "" {
		return errors.New("SX_SERVER and SX_CLIENT_SECRET are required")
	}
	if tls := strings.TrimSpace(os.Getenv("SX_TLS")); tls != "" && !strings.EqualFold(tls, "true") {
		return errors.New("Shell Agent requires SX_TLS=true")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, err = filepath.Abs(exe)
	if err != nil {
		return err
	}
	legacyPath := filepath.Join(filepath.Dir(exe), "config.yml")
	path := filepath.Join(filepath.Dir(exe), "shell-config.yml")
	id := strings.TrimSpace(os.Getenv("SX_UUID"))
	if id == "" {
		for _, candidate := range []string{path, legacyPath} {
			previous, readErr := os.ReadFile(candidate)
			if errors.Is(readErr, os.ErrNotExist) {
				continue
			}
			if readErr != nil {
				return readErr
			}
			var saved struct {
				UUID string `json:"uuid"`
			}
			if yaml.Unmarshal(previous, &saved) != nil || saved.UUID == "" {
				return errors.New("existing Agent configuration has no usable UUID")
			}
			id = saved.UUID
			break
		}
	}
	if id == "" {
		id = uuid.NewString()
	}
	parsed, err := uuid.Parse(id)
	if err != nil || parsed == uuid.Nil {
		return errors.New("invalid Agent UUID")
	}
	id = parsed.String()
	cfg := config{Server: server, ClientSecret: secret, UUID: id}
	data, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	if existing, openErr := m.OpenService(serviceName); openErr == nil {
		existing.Close()
		return errors.New("Shell Agent service already exists")
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	created := false
	if _, err = os.Stat(path); errors.Is(err, os.ErrNotExist) {
		if err = os.WriteFile(path, data, 0600); err != nil {
			return err
		}
		created = true
	} else if err == nil {
		return errors.New("Shell Agent configuration already exists without its service")
	} else {
		return err
	}
	if out, aclErr := exec.Command("icacls", filepath.Dir(path), "/inheritance:r", "/grant:r", "*S-1-5-18:(OI)(CI)F", "*S-1-5-32-544:(OI)(CI)F", "*S-1-5-19:(OI)(CI)RX").CombinedOutput(); aclErr != nil {
		if created {
			_ = os.Remove(path)
		}
		return fmt.Errorf("protecting Agent configuration: %v: %s", aclErr, strings.TrimSpace(string(out)))
	}
	s, err := m.CreateService(serviceName, exe, mgr.Config{DisplayName: "Shenxian Shell Agent", StartType: mgr.StartAutomatic, ServiceStartName: "NT AUTHORITY\\LocalService"}, "-config", path)
	if err != nil {
		if created {
			_ = os.Remove(path)
		}
		return err
	}
	defer s.Close()
	if err = s.Start(); err != nil {
		_ = s.Delete()
		if created {
			_ = os.Remove(path)
		}
		return err
	}
	fmt.Printf("Shenxian Shell Agent installed. UUID %s\n", id)
	return nil
}
