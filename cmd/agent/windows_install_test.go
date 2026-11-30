package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shenxianhq/agent/model"
	pb "github.com/shenxianhq/agent/proto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const (
	fixtureSecret = "local-windows-smoke-only"
	fixtureUUID   = "56c6dfa2-85da-4b22-aecc-c64c6e0f6f31"
)

type windowsFixture struct {
	pb.UnimplementedShenxianServiceServer
	tasks      chan pb.ShenxianService_RequestTaskServer
	heartbeats chan struct{}
	streams    chan pb.ShenxianService_IOStreamServer
	dropTasks  chan struct{}
}

func verifyFixtureCredentials(ctx context.Context) error {
	md, _ := metadata.FromIncomingContext(ctx)
	if strings.Join(md.Get("client-secret"), "") != fixtureSecret || strings.Join(md.Get("client-uuid"), "") != fixtureUUID {
		return status.Error(codes.Unauthenticated, "fixture credential mismatch")
	}
	return nil
}

func (f *windowsFixture) ReportSystemInfo2(ctx context.Context, host *pb.Host) (*pb.Uint64Receipt, error) {
	if host.GetPlatform() != "windows" || host.GetArch() == "" {
		return nil, status.Error(codes.InvalidArgument, "expected Windows identity")
	}
	return &pb.Uint64Receipt{}, verifyFixtureCredentials(ctx)
}

func (f *windowsFixture) ReportSystemState(stream pb.ShenxianService_ReportSystemStateServer) error {
	if err := verifyFixtureCredentials(stream.Context()); err != nil {
		return err
	}
	for {
		state, err := stream.Recv()
		if err != nil {
			return err
		}
		if state.GetCpu() != 0 || state.GetMemUsed() != 0 || state.GetNetInTransfer() != 0 {
			return status.Error(codes.InvalidArgument, "unexpected metric")
		}
		if err := stream.Send(&pb.Receipt{Proced: true}); err != nil {
			return err
		}
		select {
		case f.heartbeats <- struct{}{}:
		default:
		}
	}
}

func (f *windowsFixture) RequestTask(stream pb.ShenxianService_RequestTaskServer) error {
	if err := verifyFixtureCredentials(stream.Context()); err != nil {
		return err
	}
	select {
	case f.tasks <- stream:
	case <-stream.Context().Done():
		return stream.Context().Err()
	}
	select {
	case <-f.dropTasks:
		return status.Error(codes.Unavailable, "simulated disconnection")
	case <-stream.Context().Done():
		return stream.Context().Err()
	}
}

func (f *windowsFixture) IOStream(stream pb.ShenxianService_IOStreamServer) error {
	if err := verifyFixtureCredentials(stream.Context()); err != nil {
		return err
	}
	select {
	case f.streams <- stream:
	case <-stream.Context().Done():
		return stream.Context().Err()
	}
	<-stream.Context().Done()
	return stream.Context().Err()
}

func takeFixtureValue[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(20 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

func fixtureTLS(t *testing.T) (tls.Certificate, []byte) {
	t.Helper()
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, pub, private)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: private}, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func TestWindowsInstalledAgent(t *testing.T) {
	pkg := os.Getenv("SHENXIAN_TEST_PACKAGE")
	if pkg == "" {
		t.Skip("set SHENXIAN_TEST_PACKAGE on an isolated administrator Windows test host")
	}
	ps := func(args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
		defer cancel()
		return exec.CommandContext(ctx, "powershell.exe", append([]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "RemoteSigned"}, args...)...).CombinedOutput()
	}
	runPS := func(args ...string) {
		t.Helper()
		if output, err := ps(args...); err != nil {
			t.Fatalf("PowerShell: %v\n%s", err, output)
		}
	}
	runPS("-Command", "if (Get-Service ShenxianAccessAgent -ErrorAction SilentlyContinue) { exit 1 }")
	invalid := filepath.Join(t.TempDir(), "invalid.yml")
	if err := os.WriteFile(invalid, []byte("unknown_option: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	install := filepath.Join(pkg, "Install.ps1")
	if output, err := ps("-File", install, "-ConfigPath", invalid); err == nil ||
		!bytes.Contains(output, []byte("documented YAML fields")) {
		t.Fatalf("expected explicit config rejection: %v\n%s", err, output)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cert, ca := fixtureTLS(t)
	server := grpc.NewServer(grpc.Creds(credentials.NewTLS(&tls.Config{Certificates: []tls.Certificate{cert}})))
	f := &windowsFixture{
		tasks:      make(chan pb.ShenxianService_RequestTaskServer),
		heartbeats: make(chan struct{}, 1),
		streams:    make(chan pb.ShenxianService_IOStreamServer),
		dropTasks:  make(chan struct{}, 1),
	}
	pb.RegisterShenxianServiceServer(server, f)
	go server.Serve(listener)
	defer server.Stop()
	caBody := strings.ReplaceAll(strings.TrimSpace(string(ca)), "\n", "\n  ")
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte("server: "+listener.Addr().String()+"\nclient_secret: "+fixtureSecret+"\nuuid: "+fixtureUUID+"\nca_pem: |\n  "+caBody+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	runPS("-File", install, "-ConfigPath", path)
	uninstall := filepath.Join(pkg, "Uninstall.ps1")
	var removed bool
	defer func() {
		if !removed {
			if output, err := ps("-File", uninstall); err != nil {
				t.Errorf("cleanup: %v\n%s", err, output)
			}
		}
	}()
	runPS("-Command", `$s=Get-CimInstance Win32_Service -Filter "Name='ShenxianAccessAgent'"; if ($s.State -ne 'Running' -or $s.StartMode -ne 'Auto' -or $s.StartName -notmatch 'LocalService$') { exit 1 }`)
	t.Log("invalid config rollback, Windows service installation, autostart and LocalService verified")
	tasks := takeFixtureValue(t, f.tasks, "authenticated task stream")
	takeFixtureValue(t, f.heartbeats, "empty heartbeat")
	for _, taskType := range []uint64{4, 6, 11, 13, 15, 20} {
		if err := tasks.Send(&pb.Task{Type: taskType, Data: `{"StreamID":"unexpected"}`}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tasks.Send(&pb.Task{Id: 1, Type: model.TaskTypeKeepalive}); err != nil {
		t.Fatal(err)
	}
	results := make(chan *pb.TaskResult, 1)
	go func() { result, _ := tasks.Recv(); results <- result }()
	if result := takeFixtureValue(t, results, "keepalive response"); result.GetId() != 1 || result.GetType() != model.TaskTypeKeepalive {
		t.Fatalf("unexpected task result: %v", result)
	}
	select {
	case <-f.streams:
		t.Fatal("unsupported task unexpectedly opened an IO stream")
	default:
	}

	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		conn, err := echo.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
		data := make([]byte, 4)
		if _, err := io.ReadFull(conn, data); err == nil {
			_, _ = conn.Write(data)
		}
	}()
	if err := tasks.Send(&pb.Task{Type: model.TaskTypeNAT, Data: `{"StreamID":"fixture-tcp","Host":"` + echo.Addr().String() + `"}`}); err != nil {
		t.Fatal(err)
	}
	nat := takeFixtureValue(t, f.streams, "NAT stream")
	payload := []byte{0, 1, 0xfe, 0xff}
	natDone := make(chan error, 1)
	go func() {
		frame, err := nat.Recv()
		if err == nil && !bytes.Equal(frame.GetData(), []byte("\xff\x05\xff\x05fixture-tcp")) {
			err = errors.New("wrong NAT attach frame")
		}
		if err == nil {
			err = nat.Send(&pb.IOStreamData{Data: payload})
		}
		if err == nil {
			frame, err = nat.Recv()
			if err == nil && !bytes.Equal(frame.GetData(), payload) {
				err = errors.New("NAT payload changed")
			}
		}
		natDone <- err
	}()
	if err := takeFixtureValue(t, natDone, "NAT round trip"); err != nil {
		t.Fatal(err)
	}
	t.Log("authenticated heartbeat, removed task rejection and binary TCP round trip verified")

	if err := tasks.Send(&pb.Task{Type: model.TaskTypeTerminalGRPC, Data: `{"StreamID":"fixture-shell"}`}); err != nil {
		t.Fatal(err)
	}
	shell := takeFixtureValue(t, f.streams, "Shell stream")
	shellDone := make(chan error, 1)
	go func() {
		frame, err := shell.Recv()
		if err == nil && !bytes.Equal(frame.GetData(), []byte("\xff\x05\xff\x05fixture-shell")) {
			err = errors.New("wrong Shell attach frame")
		}
		if err == nil {
			err = shell.Send(&pb.IOStreamData{Data: []byte("\x00Write-Output ('SX'+'SHELL'+'-OK')\r")})
		}
		var output []byte
		for err == nil && !bytes.Contains(output, []byte("SXSHELL-OK")) && len(output) < 65536 {
			frame, err = shell.Recv()
			output = append(output, frame.GetData()...)
		}
		if err == nil && !bytes.Contains(output, []byte("SXSHELL-OK")) {
			err = errors.New("Shell output marker not found")
		}
		shellDone <- err
	}()
	if err := takeFixtureValue(t, shellDone, "PowerShell command output"); err != nil {
		t.Fatal(err)
	}
	f.dropTasks <- struct{}{}
	takeFixtureValue(t, f.tasks, "task stream reconnect")
	runPS("-Command", "Restart-Service -Name ShenxianAccessAgent -ErrorAction Stop")
	takeFixtureValue(t, f.tasks, "task stream after service restart")
	runPS("-File", uninstall)
	removed = true
	runPS("-Command", `if ((Get-Service ShenxianAccessAgent -ErrorAction SilentlyContinue) -or (Test-Path "$env:ProgramFiles\Shenxian Access Agent")) { exit 1 }`)
	t.Log("ConPTY PowerShell, reconnect, service restart and uninstall verified")
}
