package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/blang/semver"
	update "github.com/inconshreveable/go-update"

	"github.com/shenxianhq/agent/model"
	"github.com/shenxianhq/agent/pkg/util"
	pb "github.com/shenxianhq/agent/proto"
)

const (
	dashboardUpdateTimeout    = 10 * time.Minute
	dashboardUpdateCloseGrace = 10 * time.Second

	maxUpdatePayloadSize = 64 << 20
	maxUpdateBinarySize  = 256 << 20
	maxUpdateErrorLength = 512

	dashboardUpdateSource = "shenxian"
	dashboardUpdateRepo   = "abxian/agent"
)

// handleDashboardUpgradeTask installs the release that the dashboard streams to
// this agent over IOStream, for hosts that cannot reach a release server directly.
// It reports whether a new binary is in place, in which case the process must restart.
func handleDashboardUpgradeTask(parent context.Context, config *model.AgentConfig, task *pb.Task) (updated bool) {
	var target model.AgentUpdateTask
	if err := json.Unmarshal([]byte(task.GetData()), &target); err != nil || target.StreamID == "" {
		printf("面板推送更新的任务参数无效")
		return false
	}

	ctx, cancel := context.WithTimeout(parent, dashboardUpdateTimeout)
	defer cancel()
	stream, err := client.IOStream(ctx)
	if err != nil {
		printf("面板推送更新 IOStream 拨号失败: %v", err)
		return false
	}
	owner := newIOStreamWriteOwner(stream, func(error) { cancel() })
	err = owner.Send(&pb.IOStreamData{Data: append([]byte{0xff, 0x05, 0xff, 0x05}, target.StreamID...)})
	if err == nil {
		err = owner.StartKeepalive(30 * time.Second)
	}
	if err != nil {
		owner.Shutdown(ctx, err)
		printf("面板推送更新连接失败: %v", err)
		return false
	}

	updated, err = receiveDashboardUpdate(streamWithSerialSender{stream: stream, sender: owner}, config, executablePath)
	if err != nil {
		printf("面板推送更新失败: %v", err)
	}
	if updated {
		defer time.AfterFunc(dashboardUpdateCloseGrace, cancel).Stop()
	}
	if closed := owner.CloseSendAfterQuiescence(ctx); !closed.Forced && closed.Err == nil {
		drainToEOF(stream)
	}
	return updated
}

// receiveDashboardUpdate is the agent side of the exchange described at
// model.AgentUpdateTask.
func receiveDashboardUpdate(stream fsTransferStream, config *model.AgentConfig, executable string) (updated bool, err error) {
	current, unlock, err := beginDashboardUpdate(config, executable)
	if err != nil {
		_ = sendUpdateMessage(stream, model.AgentUpdateRequest{Error: updateErrorText(err)})
		return false, err
	}
	defer func() {
		unlock()
		// Keep updateInProgress set once a new binary is installed until the process restarts.
		if !updated {
			updateInProgress.Store(false)
		}
	}()

	if err := sendUpdateMessage(stream, model.AgentUpdateRequest{
		Version: current.String(),
		OS:      runtime.GOOS,
		Arch:    runtime.GOARCH,
		Source:  dashboardUpdateSource,
		Repo:    dashboardUpdateRepo,
	}); err != nil {
		return false, err
	}
	frame, err := recvUpdateFrame(stream)
	if err != nil {
		return false, fmt.Errorf("receive update manifest: %w", err)
	}
	var manifest model.AgentUpdateManifest
	if err := json.Unmarshal(frame, &manifest); err != nil {
		return false, fmt.Errorf("receive update manifest: %w", err)
	}
	if manifest.Error != "" {
		return false, errors.New(manifest.Error)
	}
	if manifest.Size == 0 {
		printf("当前版本 %v 已是最新, 无需更新", current)
		return false, nil
	}

	var result model.AgentUpdateResult
	if err = installDashboardUpdate(stream, manifest, current, executable); err != nil {
		result.Error = updateErrorText(err)
	} else {
		updated = true
		result.Installed = true
		result.Version = manifest.Version
		printf("已通过面板推送更新至: %v", manifest.Version)
	}
	if sendErr := sendUpdateMessage(stream, result); sendErr != nil {
		printf("面板推送更新结果发送失败: %v", sendErr)
	}
	return updated, err
}

// beginDashboardUpdate enforces local policy before requesting any package.
func beginDashboardUpdate(config *model.AgentConfig, executable string) (current semver.Version, releaseFile func(), err error) {
	if config.DisableForceUpdate {
		return current, nil, errors.New("disable_force_update is set on the agent")
	}
	if config.DisableCommandExecute {
		return current, nil, errors.New("disable_command_execute is set on the agent")
	}
	if config.DisableAutoUpdate {
		return current, nil, errors.New("disable_auto_update is set on the agent")
	}
	cleanVer := strings.TrimPrefix(strings.TrimSpace(version), "v")
	current, err = semver.Parse(cleanVer)
	if err != nil {
		return current, nil, fmt.Errorf("unknown agent version %q: %w", version, err)
	}
	if !updateInProgress.CompareAndSwap(false, true) {
		return current, nil, errors.New("another update is in progress")
	}
	unlock, err := acquireDashboardUpdateLock(executable)
	if err != nil {
		updateInProgress.Store(false)
		return current, nil, fmt.Errorf("acquire self-update lock: %w", err)
	}
	return current, unlock, nil
}

// acquireDashboardUpdateLock creates the same per-executable stat file used by
// doSelfUpdate so two processes sharing an executable never race.
func acquireDashboardUpdateLock(executable string) (func(), error) {
	execHash := util.MD5Sum(executable)[:7]
	tmpDir := filepath.Join(os.TempDir(), binaryName)
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return nil, err
	}
	statFile := filepath.Join(tmpDir, fmt.Sprintf("agent-%s.stat", execHash))
	f, err := os.OpenFile(statFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, errors.New("another update is in progress")
		}
		return nil, err
	}
	return func() {
		_ = f.Close()
		_ = os.Remove(statFile)
	}, nil
}

func installDashboardUpdate(stream fsTransferStream, manifest model.AgentUpdateManifest, current semver.Version, executable string) error {
	nextVerStr := strings.TrimPrefix(strings.TrimSpace(manifest.Version), "v")
	next, err := semver.Parse(nextVerStr)
	if err != nil {
		return fmt.Errorf("invalid update version %q: %w", manifest.Version, err)
	}
	if !next.GT(current) {
		return fmt.Errorf("version %v is not newer than %v", next, current)
	}

	isZip := strings.HasSuffix(manifest.Name, ".zip")
	isRawBinary := strings.HasPrefix(manifest.Name, binaryName+"-") && !strings.ContainsAny(manifest.Name, `/\`)
	if !isZip && !isRawBinary {
		return fmt.Errorf("unsupported update payload %q", manifest.Name)
	}

	payload, err := receiveUpdatePayload(stream, manifest)
	if err != nil {
		return err
	}

	var binData []byte
	if isZip {
		binData, err = extractAgentBinaryFromZip(payload)
		if err != nil {
			return err
		}
	} else {
		binData = payload
	}
	if len(binData) == 0 {
		return errors.New("empty agent binary")
	}

	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}

	// Pre-flight check on staged temp file: ad-hoc codesign (macOS) + `-v` health check.
	tmpBin := filepath.Join(os.TempDir(), fmt.Sprintf("%s-dash-new-%d%s", binaryName, os.Getpid(), ext))
	if err := os.WriteFile(tmpBin, binData, 0o755); err != nil {
		return fmt.Errorf("write staged binary: %w", err)
	}
	defer os.Remove(tmpBin)
	if err := signUpdatedBinary(tmpBin); err != nil {
		return fmt.Errorf("codesign staged binary: %w", err)
	}
	if err := verifyUpdatedBinary(tmpBin, next); err != nil {
		return fmt.Errorf("staged binary health check failed: %w", err)
	}

	// Atomic replacement with `.old` backup for rollback safety.
	oldPath := executable + ".old"
	if err := update.Apply(bytes.NewReader(binData), update.Options{
		TargetPath:  executable,
		OldSavePath: oldPath,
	}); err != nil {
		staging := filepath.Join(filepath.Dir(executable), "."+filepath.Base(executable)+".new")
		if info, statErr := os.Lstat(staging); statErr == nil && info.Mode().IsRegular() {
			_ = os.Remove(staging)
		}
		if rollbackErr := update.RollbackError(err); rollbackErr != nil {
			return fmt.Errorf("%w; the previous binary could not be restored: %w", err, rollbackErr)
		}
		return err
	}

	if err := signUpdatedBinary(executable); err != nil {
		if rerr := restoreBackup(oldPath, executable); rerr != nil {
			return fmt.Errorf("codesign installed binary failed and rollback failed (%s): %v / %v", oldPath, err, rerr)
		}
		return fmt.Errorf("codesign installed binary failed (rolled back): %w", err)
	}

	if err := verifyUpdatedBinary(executable, next); err != nil {
		if rerr := restoreBackup(oldPath, executable); rerr != nil {
			return fmt.Errorf("installed binary health check failed and rollback failed (%s): %v / %v", oldPath, err, rerr)
		}
		return fmt.Errorf("installed binary health check failed (rolled back): %w", err)
	}
	_ = os.Remove(oldPath)
	return nil
}

func extractAgentBinaryFromZip(archiveBytes []byte) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(archiveBytes), int64(len(archiveBytes)))
	if err != nil {
		return nil, fmt.Errorf("open zip archive: %w", err)
	}
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	candidates := []string{binaryName + ext, "nezha-agent" + ext}
	for _, f := range zr.File {
		base := filepath.Base(f.Name)
		matched := false
		for _, want := range candidates {
			if base == want {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("open %s in archive: %w", f.Name, err)
		}
		defer rc.Close()
		data, err := io.ReadAll(io.LimitReader(rc, maxUpdateBinarySize+1))
		if err != nil {
			return nil, fmt.Errorf("read %s from archive: %w", f.Name, err)
		}
		if int64(len(data)) > maxUpdateBinarySize {
			return nil, errors.New("extracted agent binary exceeds size limit")
		}
		if len(data) == 0 {
			return nil, errors.New("empty agent binary in archive")
		}
		return data, nil
	}
	return nil, fmt.Errorf("agent binary not found in archive")
}

func receiveUpdatePayload(stream fsTransferStream, manifest model.AgentUpdateManifest) ([]byte, error) {
	if manifest.Size <= 0 || manifest.Size > maxUpdatePayloadSize {
		return nil, fmt.Errorf("update payload of %d bytes is not accepted", manifest.Size)
	}
	var payload bytes.Buffer
	for int64(payload.Len()) < manifest.Size {
		chunk, err := recvUpdateFrame(stream)
		if err != nil {
			return nil, fmt.Errorf("receive update payload: %w", err)
		}
		payload.Write(chunk)
	}
	sum := sha256.Sum256(payload.Bytes())
	if int64(payload.Len()) != manifest.Size || !strings.EqualFold(hex.EncodeToString(sum[:]), manifest.SHA256) {
		return nil, errors.New("update payload does not match its checksum")
	}
	return payload.Bytes(), nil
}

// recvUpdateFrame skips empty keepalive frames.
func recvUpdateFrame(stream fsTransferStream) ([]byte, error) {
	for {
		message, err := stream.Recv()
		if err != nil {
			return nil, err
		}
		if data := message.GetData(); len(data) > 0 {
			return data, nil
		}
	}
}

func sendUpdateMessage(stream ioStreamSender, message any) error {
	frame, err := json.Marshal(message)
	if err != nil {
		return err
	}
	return stream.Send(&pb.IOStreamData{Data: frame})
}

func updateErrorText(err error) string {
	text := err.Error()
	if len(text) > maxUpdateErrorLength {
		text = strings.ToValidUTF8(text[:maxUpdateErrorLength], "") + "..."
	}
	return text
}
