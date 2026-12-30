//go:build !windows

package ui

import (
	"context"
	"os"
	"os/exec"
)

type mobileProcess struct{ wait, stop func() error }

func startMobileBrowserProcess(ctx context.Context, executable string, args []string, stdin, output *os.File) (*mobileProcess, error) {
	cmd := exec.CommandContext(ctx, executable, args...) //nolint:gosec // fixed test executable or allow-listed browser
	if stdin != nil {
		cmd.Stdin = stdin
	}
	cmd.Stdout, cmd.Stderr = output, output
	stop, err := startMobileCommand(cmd)
	if err != nil {
		return nil, err
	}
	return &mobileProcess{wait: cmd.Wait, stop: stop}, nil
}
