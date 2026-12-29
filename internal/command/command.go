package command

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

func RunCommand(ctx context.Context, command string, flags ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, command, flags...)
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			slog.Debug("runcommand exit error", "stderr", string(ee.Stderr))
		}
	}
	return out, err
}

// RunCommandCh starts a command and streams its combined stdout/stderr lines.
// outCh is closed after all output has been read. doneCh receives exactly one
// value with the command's final error (nil on success) and is then closed.
// A non-nil error return means the command could not be started.
func RunCommandCh(ctx context.Context, command string, flags ...string) (<-chan string, <-chan error, error) {
	cmd := exec.CommandContext(ctx, command, flags...)
	// Put the command in its own process group so cancellation also terminates
	// child processes (for example ffmpeg started by yt-dlp).
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return err
	}
	cmd.WaitDelay = 2 * time.Second

	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		stdoutR.Close()
		stdoutW.Close()
		return nil, nil, err
	}

	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW

	slog.Debug("command start", "command", command)
	if err := cmd.Start(); err != nil {
		stdoutR.Close()
		stdoutW.Close()
		stderrR.Close()
		stderrW.Close()
		return nil, nil, err
	}
	// The child process has its own descriptors; close the parent's writers so
	// readers observe EOF when the command and its children exit.
	stdoutW.Close()
	stderrW.Close()

	outCh := make(chan string, 100)
	doneCh := make(chan error, 1)

	go func() {
		var wg sync.WaitGroup
		read := func(r *os.File) {
			defer wg.Done()
			defer r.Close()
			reader := bufio.NewReader(r)
			for {
				line, err := reader.ReadString('\n')
				if line != "" {
					select {
					case outCh <- line:
					case <-ctx.Done():
						return
					}
				}
				if err != nil {
					if !errors.Is(err, io.EOF) {
						slog.Debug("command output read error", "error", err)
					}
					return
				}
			}
		}

		wg.Add(2)
		go read(stdoutR)
		go read(stderrR)

		waitErr := cmd.Wait()
		slog.Debug("command wait done", "command", command, "error", waitErr)

		readersDone := make(chan struct{})
		go func() {
			wg.Wait()
			close(readersDone)
		}()
		select {
		case <-readersDone:
		case <-time.After(2 * time.Second):
			// A descendant may have escaped the process group while keeping
			// the pipes open. Force the readers to finish.
			stdoutR.Close()
			stderrR.Close()
			<-readersDone
		}

		close(outCh)
		doneCh <- waitErr
		close(doneCh)
	}()

	return outCh, doneCh, nil
}
