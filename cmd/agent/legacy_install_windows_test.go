//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shenxianhq/agent/model"
	"golang.org/x/sys/windows/svc/mgr"
)

func TestLegacyServiceInstallAndUninstall(t *testing.T) {
	pkg := os.Getenv("SHENXIAN_TEST_PACKAGE")
	if pkg == "" {
		t.Skip("requires the isolated Windows service test package")
	}
	exe := filepath.Join(pkg, "shenxian-agent.exe")
	configPath := filepath.Join(pkg, "config.yml")
	svcName := "shenxian-agent.exe"

	// Ensure clean state before test.
	_ = exec.Command(exe, "service", "uninstall").Run()
	_ = os.Remove(configPath)

	installCmd := exec.Command(exe, "service", "install")
	installCmd.Env = append(os.Environ(),
		"SX_SERVER=127.0.0.1:1",
		"SX_CLIENT_SECRET=test-only",
		"SX_UUID=501a482a-2f18-4f55-826c-f921d6160148",
		"SX_TLS=true",
	)
	if output, err := installCmd.CombinedOutput(); err != nil {
		t.Fatalf("service install: %v: %s", err, output)
	}
	defer func() {
		_ = exec.Command(exe, "service", "uninstall").Run()
		_ = os.Remove(configPath)
	}()

	manager, err := mgr.Connect()
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Disconnect()

	s, err := manager.OpenService(svcName)
	if err != nil {
		t.Fatalf("expected original Windows service %q: %v", svcName, err)
	}
	settings, err := s.Config()
	_ = s.Close()
	if err != nil {
		t.Fatal(err)
	}
	if settings.StartType != mgr.StartAutomatic || !strings.Contains(settings.BinaryPathName, "-c") || !strings.Contains(settings.BinaryPathName, configPath) {
		t.Fatalf("unexpected service settings: %+v", settings)
	}

	var cfg model.AgentConfig
	if err := cfg.Read(configPath); err != nil {
		t.Fatalf("read saved config.yml: %v", err)
	}
	if cfg.UUID != "501a482a-2f18-4f55-826c-f921d6160148" || cfg.Server != "127.0.0.1:1" || !cfg.TLS {
		t.Fatalf("unexpected saved config: %+v", cfg)
	}

	// Uninstall must cleanly stop and delete the service (matching /sx/i and agent-install.ps1).
	uninstallCmd := exec.Command(exe, "service", "uninstall")
	if output, err := uninstallCmd.CombinedOutput(); err != nil {
		t.Fatalf("service uninstall: %v: %s", err, output)
	}
	if s2, openErr := manager.OpenService(svcName); openErr == nil {
		_ = s2.Close()
		t.Fatalf("service %q still exists after uninstall", svcName)
	}

	// Re-install over existing config.yml with empty SX_UUID must preserve UUID and update server.
	reinstallCmd := exec.Command(exe, "service", "install")
	reinstallCmd.Env = append(os.Environ(),
		"SX_SERVER=127.0.0.1:2",
		"SX_CLIENT_SECRET=test-only-2",
		"SX_UUID=",
		"SX_TLS=true",
	)
	if output, err := reinstallCmd.CombinedOutput(); err != nil {
		t.Fatalf("service reinstall: %v: %s", err, output)
	}
	var cfg2 model.AgentConfig
	if err := cfg2.Read(configPath); err != nil {
		t.Fatalf("read updated config.yml: %v", err)
	}
	if cfg2.UUID != "501a482a-2f18-4f55-826c-f921d6160148" || cfg2.Server != "127.0.0.1:2" || cfg2.ClientSecret != "test-only-2" {
		t.Fatalf("reinstall did not update config / preserve UUID: %+v", cfg2)
	}
}
