package collector

import (
	"context"
	"os/exec"
)

func localCommand(ctx context.Context, path string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, path, args...)
}

const supportsUpdateTask = false

func startUpdateTask(context.Context) error { return nil }
