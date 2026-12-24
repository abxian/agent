//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows/svc/mgr"
)

func TestLegacyServiceInstall(t *testing.T) {
	pkg := os.Getenv("SHENXIAN_TEST_PACKAGE")
	if pkg == "" {
		t.Skip("requires the isolated Windows service test package")
	}
	exe := filepath.Join(pkg, "ShenxianShellAgent.exe")
	configPath := filepath.Join(pkg, "shell-config.yml")
	if _, err := os.Stat(configPath); err == nil {
		t.Fatal("test package already has a legacy configuration")
	}
	command := exec.Command(exe, "service", "install")
	command.Env = append(os.Environ(), "SX_SERVER=127.0.0.1:1", "SX_CLIENT_SECRET=test-only", "SX_UUID=501a482a-2f18-4f55-826c-f921d6160148", "SX_TLS=true")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("service install: %v: %s", err, output)
	}
	manager, err := mgr.Connect()
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Disconnect()
	service, err := manager.OpenService(serviceName)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = service.Control(1)
		_ = service.Delete()
		_ = service.Close()
		_ = os.Remove(configPath)
	}()
	settings, err := service.Config()
	if err != nil {
		t.Fatal(err)
	}
	if settings.StartType != mgr.StartAutomatic || !strings.Contains(settings.BinaryPathName, configPath) {
		t.Fatalf("unexpected service settings: %+v", settings)
	}
	config, err := readConfig(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if config.UUID != "501a482a-2f18-4f55-826c-f921d6160148" {
		t.Fatal("UUID was not preserved")
	}
}
