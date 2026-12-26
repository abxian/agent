package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/blang/semver"
	"google.golang.org/grpc"

	"github.com/shenxianhq/agent/model"
	pb "github.com/shenxianhq/agent/proto"
)

type scriptedUpdateStream struct {
	pb.ShenxianService_IOStreamClient
	frames [][]byte
	sent   [][]byte
	closed bool
}

func (s *scriptedUpdateStream) Send(message *pb.IOStreamData) error {
	s.sent = append(s.sent, slices.Clone(message.GetData()))
	return nil
}

func (s *scriptedUpdateStream) Recv() (*pb.IOStreamData, error) {
	if len(s.frames) == 0 {
		return nil, io.EOF
	}
	frame := s.frames[0]
	s.frames = s.frames[1:]
	return &pb.IOStreamData{Data: frame}, nil
}

func (s *scriptedUpdateStream) CloseSend() error { s.closed = true; return nil }
func (*scriptedUpdateStream) Context() context.Context { return context.Background() }

func decodeUpdateFrame[T any](t *testing.T, frame []byte) (message T) {
	t.Helper()
	if err := json.Unmarshal(frame, &message); err != nil {
		t.Fatalf("frame %q: %v", frame, err)
	}
	return message
}

func makeZipPayload(t *testing.T, name string, binary []byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	zw := zip.NewWriter(&buffer)
	f, err := zw.Create(name)
	if err == nil {
		_, err = f.Write(binary)
	}
	if err == nil {
		err = zw.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func agentBinaryName() string {
	if runtime.GOOS == "windows" {
		return binaryName + ".exe"
	}
	return binaryName
}

func rawManifestFor(ver string, payload []byte) model.AgentUpdateManifest {
	sum := sha256.Sum256(payload)
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	return model.AgentUpdateManifest{
		Version: ver,
		Name:    binaryName + "-" + runtime.GOOS + "-" + runtime.GOARCH + ext,
		Size:    int64(len(payload)),
		SHA256:  hex.EncodeToString(sum[:]),
	}
}

func zipManifestFor(ver string, payload []byte) model.AgentUpdateManifest {
	sum := sha256.Sum256(payload)
	return model.AgentUpdateManifest{
		Version: ver,
		Name:    binaryName + "_" + runtime.GOOS + "_" + runtime.GOARCH + ".zip",
		Size:    int64(len(payload)),
		SHA256:  hex.EncodeToString(sum[:]),
	}
}

func updateFrames(t *testing.T, manifest model.AgentUpdateManifest, payload []byte) [][]byte {
	t.Helper()
	header, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	frames := [][]byte{{}, header, {}}
	for chunk := range slices.Chunk(payload, 7) {
		frames = append(frames, chunk, []byte{})
	}
	return frames
}

func installedTestAgent(t *testing.T, current string) string {
	t.Helper()
	prevVer := version
	prevSign := signUpdatedBinary
	prevVerify := verifyUpdatedBinary
	version = current
	signUpdatedBinary = func(string) error { return nil }
	verifyUpdatedBinary = func(string, semver.Version) error { return nil }
	t.Cleanup(func() {
		updateInProgress.Store(false)
		version = prevVer
		signUpdatedBinary = prevSign
		verifyUpdatedBinary = prevVerify
	})
	executable := filepath.Join(t.TempDir(), agentBinaryName())
	if err := os.WriteFile(executable, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	return executable
}

func requireExecutable(t *testing.T, executable, want string) {
	t.Helper()
	got, err := os.ReadFile(executable)
	if err != nil || string(got) != want {
		t.Fatalf("executable = %q, %v; want %q", got, err, want)
	}
}

func TestDashboardUpdateInstallsRawShenxianBinary(t *testing.T) {
	executable := installedTestAgent(t, "v2.4.1")
	payload := []byte("new-shenxian-raw-binary")
	stream := &scriptedUpdateStream{frames: updateFrames(t, rawManifestFor("2.5.0", payload), payload)}

	updated, err := receiveDashboardUpdate(stream, &model.AgentConfig{}, executable)
	if err != nil || !updated {
		t.Fatalf("updated=%v err=%v", updated, err)
	}
	requireExecutable(t, executable, "new-shenxian-raw-binary")
	if len(stream.sent) != 2 {
		t.Fatalf("sent %d frames, want 2", len(stream.sent))
	}
	req := decodeUpdateFrame[model.AgentUpdateRequest](t, stream.sent[0])
	if want := (model.AgentUpdateRequest{
		Version: "2.4.1",
		OS:      runtime.GOOS,
		Arch:    runtime.GOARCH,
		Source:  dashboardUpdateSource,
		Repo:    dashboardUpdateRepo,
	}); req != want {
		t.Fatalf("request = %+v, want %+v", req, want)
	}
	res := decodeUpdateFrame[model.AgentUpdateResult](t, stream.sent[1])
	if res != (model.AgentUpdateResult{Installed: true, Version: "2.5.0"}) {
		t.Fatalf("result = %+v", res)
	}
	if !updateInProgress.Load() || doSelfUpdate(updateConfigTuple{}, false) {
		t.Fatal("a self-update must not run while awaiting restart after dashboard update")
	}
}

func TestDashboardUpdateInstallsZipArchive(t *testing.T) {
	executable := installedTestAgent(t, "2.4.1")
	archive := makeZipPayload(t, agentBinaryName(), []byte("new-zipped-binary"))
	stream := &scriptedUpdateStream{frames: updateFrames(t, zipManifestFor("2.5.0", archive), archive)}

	updated, err := receiveDashboardUpdate(stream, &model.AgentConfig{}, executable)
	if err != nil || !updated {
		t.Fatalf("updated=%v err=%v", updated, err)
	}
	requireExecutable(t, executable, "new-zipped-binary")
}

func TestDashboardUpdateRollsBackOnPostInstallHealthCheckFailure(t *testing.T) {
	executable := installedTestAgent(t, "2.4.1")
	calls := 0
	verifyUpdatedBinary = func(_ string, _ semver.Version) error {
		calls++
		if calls == 2 {
			return errors.New("post-install -v crashed")
		}
		return nil
	}
	payload := []byte("bad-after-install-binary")
	stream := &scriptedUpdateStream{frames: updateFrames(t, rawManifestFor("2.5.0", payload), payload)}

	updated, err := receiveDashboardUpdate(stream, &model.AgentConfig{}, executable)
	if updated || err == nil || !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("expected rollback error, got updated=%v err=%v", updated, err)
	}
	requireExecutable(t, executable, "old binary")
	if updateInProgress.Load() {
		t.Fatal("rollback failure must release updateInProgress for retries")
	}
}

func TestDashboardUpdateRejectsInvalidPayloads(t *testing.T) {
	goodZip := makeZipPayload(t, agentBinaryName(), []byte("new binary"))
	emptyZip := makeZipPayload(t, agentBinaryName(), nil)
	otherZip := makeZipPayload(t, "README.md", []byte("not agent"))
	validZip := zipManifestFor("2.5.0", goodZip)
	with := func(change func(*model.AgentUpdateManifest)) model.AgentUpdateManifest {
		m := validZip
		change(&m)
		return m
	}
	for name, tc := range map[string]struct {
		manifest model.AgentUpdateManifest
		payload  []byte
		want     string
	}{
		"same version":        {zipManifestFor("2.4.1", goodZip), goodZip, "not newer"},
		"older version":       {zipManifestFor("2.4.0", goodZip), goodZip, "not newer"},
		"invalid version":     {zipManifestFor("latest", goodZip), goodZip, "invalid update version"},
		"checksum mismatch":   {with(func(m *model.AgentUpdateManifest) { m.SHA256 = strings.Repeat("0", 64) }), goodZip, "checksum"},
		"missing checksum":    {with(func(m *model.AgentUpdateManifest) { m.SHA256 = "" }), goodZip, "checksum"},
		"truncated":           {validZip, goodZip[:len(goodZip)-1], "receive update payload"},
		"too large":           {with(func(m *model.AgentUpdateManifest) { m.Size = maxUpdatePayloadSize + 1 }), nil, "not accepted"},
		"unsupported name":    {with(func(m *model.AgentUpdateManifest) { m.Name = "evil.sh" }), goodZip, "unsupported update payload"},
		"empty zip binary":    {zipManifestFor("2.5.0", emptyZip), emptyZip, "empty"},
		"missing from zip":    {zipManifestFor("2.5.0", otherZip), otherZip, "not found"},
		"corrupt zip archive": {zipManifestFor("2.5.0", []byte("not-a-zip")), []byte("not-a-zip"), "zip"},
	} {
		t.Run(name, func(t *testing.T) {
			executable := installedTestAgent(t, "2.4.1")
			stream := &scriptedUpdateStream{frames: updateFrames(t, tc.manifest, tc.payload)}
			updated, err := receiveDashboardUpdate(stream, &model.AgentConfig{}, executable)
			if updated || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("updated=%v err=%v; want error containing %q", updated, err, tc.want)
			}
			requireExecutable(t, executable, "old binary")
			if updateInProgress.Load() {
				t.Fatal("failed update left updateInProgress set")
			}
		})
	}
}

func TestDashboardUpdateRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		config  model.AgentConfig
		version string
		busy    bool
		want    string
	}{
		"force update disabled": {config: model.AgentConfig{DisableForceUpdate: true}, version: "2.4.1", want: "disable_force_update"},
		"auto update disabled":  {config: model.AgentConfig{DisableAutoUpdate: true}, version: "2.4.1", want: "disable_auto_update"},
		"commands disabled":     {config: model.AgentConfig{DisableCommandExecute: true}, version: "2.4.1", want: "disable_command_execute"},
		"unversioned build":     {version: "", want: "unknown agent version"},
		"update in progress":    {version: "2.4.1", busy: true, want: "in progress"},
	} {
		t.Run(name, func(t *testing.T) {
			executable := installedTestAgent(t, tc.version)
			if tc.busy {
				updateInProgress.Store(true)
			}
			payload := []byte("new binary")
			stream := &scriptedUpdateStream{frames: updateFrames(t, rawManifestFor("2.5.0", payload), payload)}
			updated, err := receiveDashboardUpdate(stream, &tc.config, executable)
			if updated || err == nil {
				t.Fatalf("updated=%v err=%v", updated, err)
			}
			requireExecutable(t, executable, "old binary")
			if len(stream.sent) != 1 {
				t.Fatalf("sent %d frames, want refusal only", len(stream.sent))
			}
			req := decodeUpdateFrame[model.AgentUpdateRequest](t, stream.sent[0])
			if !strings.Contains(req.Error, tc.want) || req.Version != "" {
				t.Fatalf("refusal = %+v, want %q", req, tc.want)
			}
		})
	}
}

type scriptedUpdateClient struct {
	pb.ShenxianServiceClient
	stream pb.ShenxianService_IOStreamClient
}

func (c *scriptedUpdateClient) IOStream(context.Context, ...grpc.CallOption) (pb.ShenxianService_IOStreamClient, error) {
	return c.stream, nil
}

func TestDashboardUpgradeTaskAttachesAndRequestsRestart(t *testing.T) {
	prevClient, prevExec, prevExit := client, executablePath, exitAfterUpdate
	t.Cleanup(func() { client, executablePath, exitAfterUpdate = prevClient, prevExec, prevExit })

	executablePath = installedTestAgent(t, "2.4.1")
	payload := []byte("restarted-binary")
	stream := &scriptedUpdateStream{frames: updateFrames(t, rawManifestFor("2.5.0", payload), payload)}
	client = &scriptedUpdateClient{stream: stream}

	exited := false
	exitAfterUpdate = func() { exited = true }

	if handleDashboardUpgradeTask(t.Context(), &model.AgentConfig{}, &pb.Task{Data: `{"stream_id":""}`}) || len(stream.sent) != 0 {
		t.Fatal("empty stream_id must be ignored")
	}

	doTaskWithSnapshot(t.Context(), &model.AgentConfig{}, &pb.Task{
		Type: model.TaskTypeUpgradeFromDashboard,
		Data: `{"stream_id":"stream-1"}`,
	})
	if !exited {
		t.Fatal("successful dashboard upgrade must trigger exitAfterUpdate")
	}
	requireExecutable(t, executablePath, "restarted-binary")
	if string(stream.sent[0]) != "\xff\x05\xff\x05stream-1" || !stream.closed {
		t.Fatalf("hello=%q closed=%v", stream.sent[0], stream.closed)
	}
}

func TestResolveAgentUpdateBaseURL(t *testing.T) {
	t.Setenv("SX_AGENT_UPDATE_BASE_URL", "")
	if got := resolveAgentUpdateBaseURL(); got != "https://shell.010199.xyz:5443/files/shenxian-agent/releases" {
		t.Fatalf("default base=%q", got)
	}

	t.Setenv("SX_AGENT_UPDATE_BASE_URL", "https://custom.example.com/files/agent///")
	if got := resolveAgentUpdateBaseURL(); got != "https://custom.example.com/files/agent" {
		t.Fatalf("override base=%q", got)
	}

	t.Setenv("SX_AGENT_UPDATE_BASE_URL", "http://insecure.example.com/files/agent")
	if got := resolveAgentUpdateBaseURL(); got != dufsAgentBase {
		t.Fatalf("insecure override must fall back, got=%q", got)
	}
}
