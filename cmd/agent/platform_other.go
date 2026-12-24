//go:build !windows

package main

import (
	"context"
	"fmt"
)

func installLegacyService() error { return fmt.Errorf("service install requires Windows") }

func runPlatform(ctx context.Context, path string) error {
	c, err := readConfig(path)
	if err != nil {
		return err
	}
	return runAgent(ctx, c)
}
