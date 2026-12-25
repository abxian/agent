package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/md5"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"path/filepath"
	"runtime"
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
	fixtureSecret = "local-proxy-shell-agent-test-secret"
	fixtureUUID   = "56c6dfa2-85da-4b22-aecc-c64c6e0f6f31"
)

type shellFixture struct {
	pb.UnimplementedShenxianServiceServer
	hosts      chan *pb.Host
	tasks      chan pb.ShenxianService_RequestTaskServer
	heartbeats chan *pb.State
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

func (f *shellFixture) ReportSystemInfo2(ctx context.Context, host *pb.Host) (*pb.Uint64Receipt, error) {
	if err := verifyFixtureCredentials(ctx); err != nil {
		return nil, err
	}
	select {
	case f.hosts <- host:
	default:
	}
	return &pb.Uint64Receipt{Data: 1}, nil
}

func (f *shellFixture) ReportSystemState(stream pb.ShenxianService_ReportSystemStateServer) error {
	if err := verifyFixtureCredentials(stream.Context()); err != nil {
		return err
	}
	for {
		state, err := stream.Recv()
		if err != nil {
			return err
		}
		if err := stream.Send(&pb.Receipt{Proced: true}); err != nil {
			return err
		}
		select {
		case f.heartbeats <- state:
		default:
		}
	}
}

func (f *shellFixture) RequestTask(stream pb.ShenxianService_RequestTaskServer) error {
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

func (f *shellFixture) IOStream(stream pb.ShenxianService_IOStreamServer) error {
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
	case <-time.After(15 * time.Second):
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

func TestBuildServiceConfigMatchesOriginal(t *testing.T) {
	exe := filepath.Join("/opt/shenxian/agent", "shenxian-agent")
	defCfg := filepath.Join("/opt/shenxian/agent", "config.yml")

	sc := buildServiceConfig(exe, defCfg, defCfg)
	if sc.Name != "shenxian-agent" || sc.DisplayName != "shenxian-agent" {
		t.Fatalf("unexpected default service name: %+v", sc)
	}
	if len(sc.Arguments) != 2 || sc.Arguments[0] != "-c" || sc.Arguments[1] != defCfg {
		t.Fatalf("unexpected service arguments: %+v", sc.Arguments)
	}
	if sc.WorkingDirectory != filepath.Dir(exe) {
		t.Fatalf("unexpected working dir: %q", sc.WorkingDirectory)
	}
	if sc.Option["OnFailure"] != "restart" {
		t.Fatalf("expected OnFailure=restart, got %+v", sc.Option)
	}

	customCfg := filepath.Join("/etc/shenxian", "custom.yml")
	sum := md5.Sum([]byte(customCfg))
	wantName := "shenxian-agent-" + hex.EncodeToString(sum[:])[:7]
	customSC := buildServiceConfig(exe, defCfg, customCfg)
	if customSC.Name != wantName {
		t.Fatalf("expected custom service name %q, got %q", wantName, customSC.Name)
	}
}

func TestProxyAndShellAgentLoopbackTLS(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cert, ca := fixtureTLS(t)
	server := grpc.NewServer(grpc.Creds(credentials.NewTLS(&tls.Config{Certificates: []tls.Certificate{cert}})))
	f := &shellFixture{
		hosts:      make(chan *pb.Host, 4),
		tasks:      make(chan pb.ShenxianService_RequestTaskServer, 4),
		heartbeats: make(chan *pb.State, 4),
		streams:    make(chan pb.ShenxianService_IOStreamServer, 4),
		dropTasks:  make(chan struct{}, 2),
	}
	pb.RegisterShenxianServiceServer(server, f)
	go server.Serve(listener)
	defer server.Stop()

	cfg := model.AgentConfig{
		Server:       listener.Addr().String(),
		ClientSecret: fixtureSecret,
		UUID:         fixtureUUID,
		TLS:          true,
		CAPEM:        string(ca),
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("cfg.Validate: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runAgent(ctx, cfg) }()
	defer func() {
		cancel()
		<-done
	}()

	host := takeFixtureValue(t, f.hosts, "minimal host registration")
	if host.GetPlatform() != runtime.GOOS || host.GetArch() == "" || host.GetMemTotal() != 0 || len(host.GetCpu()) != 0 {
		t.Fatalf("unexpected host info (should be minimal without hardware metrics): %+v", host)
	}

	state := takeFixtureValue(t, f.heartbeats, "empty heartbeat")
	if state.GetCpu() != 0 || state.GetMemUsed() != 0 || state.GetNetInTransfer() != 0 || state.GetProcessCount() != 0 {
		t.Fatalf("expected empty state heartbeat, got %+v", state)
	}

	tasks := takeFixtureValue(t, f.tasks, "task stream")

	// Removed task types (Command, Ping, Upgrade, FM, MCP, etc.) must be ignored.
	for _, taskType := range []uint64{1, 2, 3, 4, 6, 10, 11, 13, 15, 20} {
		if err := tasks.Send(&pb.Task{Type: taskType, Data: `{"StreamID":"unexpected"}`}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tasks.Send(&pb.Task{Id: 42, Type: model.TaskTypeKeepalive}); err != nil {
		t.Fatal(err)
	}
	results := make(chan *pb.TaskResult, 1)
	go func() { r, _ := tasks.Recv(); results <- r }()
	if res := takeFixtureValue(t, results, "keepalive reply"); res.GetId() != 42 || res.GetType() != model.TaskTypeKeepalive {
		t.Fatalf("unexpected keepalive result: %+v", res)
	}
	select {
	case <-f.streams:
		t.Fatal("removed task type unexpectedly opened an IO stream")
	default:
	}

	// 1. Verify TCP NAT proxy forwarding end-to-end.
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	go func() {
		for {
			conn, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}(conn)
		}
	}()

	if err := tasks.Send(&pb.Task{Type: model.TaskTypeNAT, Data: `{"StreamID":"loopback-nat","Host":"` + echoLn.Addr().String() + `"}`}); err != nil {
		t.Fatal(err)
	}
	natStream := takeFixtureValue(t, f.streams, "NAT IO stream")
	natDone := make(chan error, 1)
	go func() {
		frame, err := natStream.Recv()
		if err == nil && !bytes.Equal(frame.GetData(), []byte("\xff\x05\xff\x05loopback-nat")) {
			err = errors.New("wrong NAT attach frame")
		}
		if err == nil {
			err = natStream.Send(&pb.IOStreamData{Data: []byte("SXPROXY-NAT-OK")})
		}
		var echoed []byte
		for err == nil && !bytes.Contains(echoed, []byte("SXPROXY-NAT-OK")) && len(echoed) < 4096 {
			frame, err = natStream.Recv()
			echoed = append(echoed, frame.GetData()...)
		}
		if err == nil && !bytes.Contains(echoed, []byte("SXPROXY-NAT-OK")) {
			err = errors.New("NAT echo payload not received")
		}
		natDone <- err
	}()
	if err := takeFixtureValue(t, natDone, "NAT bidirectional echo"); err != nil {
		t.Fatal(err)
	}

	// 2. Verify interactive Shell end-to-end.
	if err := tasks.Send(&pb.Task{Type: model.TaskTypeTerminalGRPC, Data: `{"StreamID":"loopback-shell"}`}); err != nil {
		t.Fatal(err)
	}
	shell := takeFixtureValue(t, f.streams, "Shell IO stream")
	shellDone := make(chan error, 1)
	go func() {
		frame, err := shell.Recv()
		if err == nil && !bytes.Equal(frame.GetData(), []byte("\xff\x05\xff\x05loopback-shell")) {
			err = errors.New("wrong Shell attach frame")
		}
		cmd := "\x00echo SXSHELL-LOOPBACK-OK\r"
		if runtime.GOOS == "windows" {
			cmd = "\x00Write-Output ('SXSHELL'+'-LOOPBACK-'+'OK')\r"
		}
		if err == nil {
			err = shell.Send(&pb.IOStreamData{Data: []byte(cmd)})
		}
		var output []byte
		for err == nil && !bytes.Contains(output, []byte("SXSHELL-LOOPBACK-OK")) && len(output) < 65536 {
			frame, err = shell.Recv()
			output = append(output, frame.GetData()...)
		}
		if err == nil && !bytes.Contains(output, []byte("SXSHELL-LOOPBACK-OK")) {
			err = errors.New("Shell output marker not found")
		}
		shellDone <- err
	}()
	if err := takeFixtureValue(t, shellDone, "Shell command output"); err != nil {
		t.Fatal(err)
	}

	// 3. Verify automatic reconnect when task stream drops.
	f.dropTasks <- struct{}{}
	takeFixtureValue(t, f.tasks, "reconnected task stream")
}

func TestProxyAndShellAgentLoopbackPlaintext(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	f := &shellFixture{
		hosts:      make(chan *pb.Host, 2),
		tasks:      make(chan pb.ShenxianService_RequestTaskServer, 2),
		heartbeats: make(chan *pb.State, 2),
		streams:    make(chan pb.ShenxianService_IOStreamServer, 2),
		dropTasks:  make(chan struct{}, 1),
	}
	pb.RegisterShenxianServiceServer(server, f)
	go server.Serve(listener)
	defer server.Stop()

	cfg := model.AgentConfig{
		Server:       listener.Addr().String(),
		ClientSecret: fixtureSecret,
		UUID:         fixtureUUID,
		TLS:          false,
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("cfg.Validate: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runAgent(ctx, cfg) }()
	defer func() {
		cancel()
		<-done
	}()

	takeFixtureValue(t, f.hosts, "plaintext host registration")
	takeFixtureValue(t, f.heartbeats, "plaintext empty heartbeat")
	takeFixtureValue(t, f.tasks, "plaintext task stream")
}
