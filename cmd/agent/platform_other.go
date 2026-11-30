//go:build !windows

package main

import "context"

func runPlatform(ctx context.Context, path string) error {
	c, err := readConfig(path)
	if err != nil {
		return err
	}
	return runAgent(ctx, c)
}
