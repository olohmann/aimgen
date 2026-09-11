package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

func newTokenCommand(ctx context.Context, text string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "cmd.exe")
	// cmd.exe does not use the CommandLineToArgvW quoting applied to Args.
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /D /S /C "` + text + `"`}
	cmd.Cancel = func() error {
		killCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		err := exec.CommandContext(killCtx, "taskkill.exe", "/PID", strconv.Itoa(cmd.Process.Pid), "/T", "/F").Run()
		if err == nil {
			return nil
		}
		killErr := cmd.Process.Kill()
		if errors.Is(killErr, os.ErrProcessDone) {
			return os.ErrProcessDone
		}
		return fmt.Errorf("stopping token command process tree: %w", errors.Join(err, killErr))
	}
	return cmd
}
