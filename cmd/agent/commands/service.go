package commands

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/nezhahq/service"
)

type Program struct {
	Exit    chan struct{}
	Service service.Service
	Run     func(context.Context)

	mu       sync.Mutex
	cancel   context.CancelFunc
	done     chan struct{}
	stopOnce sync.Once
}

func (p *Program) Start(s service.Service) error {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	p.mu.Lock()
	p.cancel = cancel
	p.done = done
	p.mu.Unlock()
	go p.run(ctx, done)
	return nil
}

func (p *Program) Stop(s service.Service) error {
	p.stopOnce.Do(func() {
		if p.Exit != nil {
			close(p.Exit)
		}
		p.mu.Lock()
		cancel := p.cancel
		done := p.done
		p.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		if done != nil {
			select {
			case <-done:
			case <-time.After(10 * time.Second):
			}
		}
	})
	if service.Interactive() {
		os.Exit(0)
	}
	return nil
}

func (p *Program) run(ctx context.Context, done chan struct{}) {
	p.Run(ctx)
	close(done)
	if ctx.Err() != nil {
		return
	}
	if service.Interactive() {
		_ = p.Stop(p.Service)
	} else if p.Service != nil {
		_ = p.Service.Stop()
	}
}
