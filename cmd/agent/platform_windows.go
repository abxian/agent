package main

import (
	"context"
	"log"

	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/eventlog"
)

func runPlatform(ctx context.Context, path string) error {
	isService, err := svc.IsWindowsService()
	if err != nil {
		return err
	}
	if !isService {
		c, err := readConfig(path)
		if err != nil {
			return err
		}
		return runAgent(ctx, c)
	}
	return svc.Run(serviceName, accessService{path: path})
}

type accessService struct {
	path string
}

func (a accessService) Execute(_ []string, requests <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	changes <- svc.Status{State: svc.StartPending, WaitHint: 15000}
	events, err := eventlog.Open(serviceName)
	if err == nil {
		defer events.Close()
		log.SetOutput(eventLogWriter{events})
	}
	c, err := readConfig(a.path)
	if err != nil {
		log.Print(err)
		return true, 1
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runAgent(ctx, c) }()
	current := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	changes <- current
	for {
		select {
		case err := <-done:
			if err != nil {
				log.Print(err)
				return true, 2
			}
			return false, 0
		case request := <-requests:
			switch request.Cmd {
			case svc.Interrogate:
				changes <- current
			case svc.Stop, svc.Shutdown:
				current = svc.Status{State: svc.StopPending, WaitHint: 20000}
				changes <- current
				cancel()
			}
		}
	}
}

type eventLogWriter struct {
	log *eventlog.Log
}

func (w eventLogWriter) Write(p []byte) (int, error) {
	return len(p), w.log.Info(1, string(p))
}
