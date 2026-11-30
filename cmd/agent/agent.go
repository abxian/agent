package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"runtime"
	"sync"
	"time"

	"github.com/shenxianhq/agent/model"
	pb "github.com/shenxianhq/agent/proto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
)

const (
	heartbeatInterval = 5 * time.Second
	rpcTimeout        = 15 * time.Second
	sessionLimit      = 64
)

func runAgent(ctx context.Context, c config) error {
	// The passthrough resolver preserves the exact operator-specified endpoint.
	conn, err := grpc.NewClient("passthrough:///"+c.Server,
		grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
			MinVersion: tls.VersionTLS12,
			RootCAs:    c.roots,
		})),
		grpc.WithPerRPCCredentials(model.NewAuthHandler(c.ClientSecret, c.UUID, true)),
		grpc.WithKeepaliveParams(keepalive.ClientParameters{
			Time:    60 * time.Second,
			Timeout: rpcTimeout,
		}),
	)
	if err != nil {
		return errors.New("could not initialize the dashboard connection")
	}
	defer conn.Close()

	client := pb.NewShenxianServiceClient(conn)
	delay := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := runConnection(ctx, client, c)
		if ctx.Err() != nil {
			break
		}
		log.Printf("Dashboard connection ended: %v", err)
		if time.Since(start) >= time.Minute {
			delay = time.Second
		}
		if !wait(ctx, delay+rand.N(delay/2)) {
			break
		}
		delay = min(2*delay, 10*time.Second)
	}
	return nil
}

func runConnection(parent context.Context, client pb.ShenxianServiceClient, c config) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	registration, stopRegistration := context.WithTimeout(ctx, rpcTimeout)
	_, err := client.ReportSystemInfo2(registration, &pb.Host{
		Platform: runtime.GOOS,
		Arch:     runtime.GOARCH,
		Version:  version,
	})
	stopRegistration()
	if err != nil {
		return fmt.Errorf("registering with dashboard: %w", err)
	}

	errs := make(chan error, 2)
	go func() { errs <- runHeartbeat(ctx, client) }()
	go func() { errs <- receiveTasks(ctx, client, c) }()
	err = <-errs
	cancel()
	<-errs
	return err
}

func runHeartbeat(parent context.Context, client pb.ShenxianServiceClient) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stream, err := client.ReportSystemState(ctx)
	if err != nil {
		return fmt.Errorf("opening heartbeat stream: %w", err)
	}
	for {
		timeout := time.AfterFunc(rpcTimeout, cancel)
		err = stream.Send(&pb.State{})
		if err == nil {
			_, err = stream.Recv()
		}
		timeout.Stop()
		if err != nil {
			return fmt.Errorf("heartbeat: %w", err)
		}
		if !wait(ctx, heartbeatInterval) {
			return ctx.Err()
		}
	}
}

func receiveTasks(parent context.Context, client pb.ShenxianServiceClient, c config) error {
	ctx, cancel := context.WithCancel(parent)
	var sessions sync.WaitGroup
	defer func() {
		cancel()
		sessions.Wait()
	}()
	stream, err := client.RequestTask(ctx)
	if err != nil {
		return fmt.Errorf("opening task stream: %w", err)
	}

	gates := taskFeatureGates{disableCommandExecute: c.DisableShell, disableNat: c.DisableNAT}
	terminal, nat := newTerminalHandler(client), newNATHandler(client)
	slots := make(chan struct{}, sessionLimit)
	for {
		task, err := stream.Recv()
		if err != nil {
			return fmt.Errorf("receiving dashboard tasks: %w", err)
		}
		var run func(context.Context, taskFeatureGates, *pb.Task)
		switch task.GetType() {
		case model.TaskTypeKeepalive:
			if err := stream.Send(&pb.TaskResult{Id: task.GetId(), Type: task.GetType()}); err != nil {
				return fmt.Errorf("replying to dashboard keepalive: %w", err)
			}
			continue
		case model.TaskTypeTerminalGRPC:
			run = terminal.run
		case model.TaskTypeNAT:
			run = nat.run
		default:
			continue
		}

		select {
		case slots <- struct{}{}:
			sessions.Go(func() {
				defer func() { <-slots }()
				run(ctx, gates, task)
			})
		default:
			log.Print("Concurrent Shell and NAT session limit reached")
		}
	}
}

func wait(ctx context.Context, interval time.Duration) bool {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
