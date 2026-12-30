package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"agy-byom/internal/antigravity"
	"agy-byom/internal/config"
	"agy-byom/internal/filelock"
)

const (
	supervisorLockName     = "serve-supervisor.lock"
	supervisorMinBackoff   = 500 * time.Millisecond
	supervisorMaxBackoff   = 5 * time.Second
	supervisorHealthyReset = 30 * time.Second
	supervisorStopTimeout  = 5 * time.Second
)

func supervisorLockDir(cfgPath string) (string, error) {
	if strings.TrimSpace(cfgPath) != "" {
		abs, err := filepath.Abs(cfgPath)
		if err != nil {
			return "", err
		}
		return filepath.Dir(abs), nil
	}
	return config.DefaultConfigDir()
}

func supervisorChildArgs(cfgPath string, port int) []string {
	args := []string{"serve"}
	if strings.TrimSpace(cfgPath) != "" {
		args = append(args, "--config", cfgPath)
	}
	if port > 0 {
		args = append(args, "--port", strconv.Itoa(port))
	}
	return args
}

// nextSupervisorBackoff computes the next retry delay after a child exit.
// When the child ran healthy for at least supervisorHealthyReset, the delay
// resets to supervisorMinBackoff.
func nextSupervisorBackoff(current, ran time.Duration) time.Duration {
	if ran >= supervisorHealthyReset {
		return supervisorMinBackoff
	}
	if current < supervisorMinBackoff {
		return supervisorMinBackoff
	}
	next := current * 2
	if next > supervisorMaxBackoff {
		return supervisorMaxBackoff
	}
	return next
}

type supervisorChild interface {
	Wait() error
	Stop(timeout time.Duration)
}

type supervisorDeps struct {
	startChild func() (supervisorChild, error)
	sleep      func(ctx context.Context, d time.Duration) bool
	now        func() time.Time
	logf       func(format string, args ...any)
}

func superviseLoop(ctx context.Context, deps supervisorDeps) error {
	if deps.now == nil {
		deps.now = time.Now
	}
	if deps.sleep == nil {
		deps.sleep = sleepWithContext
	}
	if deps.logf == nil {
		deps.logf = func(string, ...any) {}
	}

	backoff := supervisorMinBackoff
	for {
		if ctx.Err() != nil {
			return nil
		}

		started := deps.now()
		child, err := deps.startChild()
		if err != nil {
			deps.logf("[supervisor] failed to start gateway child: %v (retrying in %s)\n", err, backoff)
			if !deps.sleep(ctx, backoff) {
				return nil
			}
			backoff = nextSupervisorBackoff(backoff, 0)
			continue
		}

		waitDone := make(chan error, 1)
		go func() {
			waitDone <- child.Wait()
		}()

		select {
		case <-ctx.Done():
			deps.logf("[supervisor] shutdown requested; stopping gateway child...\n")
			child.Stop(supervisorStopTimeout)
			<-waitDone
			deps.logf("[supervisor] gateway child stopped cleanly\n")
			return nil
		case err := <-waitDone:
			ran := deps.now().Sub(started)
			if err == nil {
				deps.logf("[supervisor] gateway exited cleanly after %s; supervisor exiting\n", ran.Truncate(time.Millisecond))
				return nil
			}
			delay := backoff
			if ran >= supervisorHealthyReset {
				delay = supervisorMinBackoff
			}
			deps.logf("[supervisor] gateway exited after %s: %v (restarting in %s)\n", ran.Truncate(time.Millisecond), err, delay)
			if !deps.sleep(ctx, delay) {
				return nil
			}
			if ran >= supervisorHealthyReset {
				backoff = nextSupervisorBackoff(supervisorMinBackoff, 0)
			} else {
				backoff = nextSupervisorBackoff(backoff, ran)
			}
		}
	}
}

func sleepWithContext(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func cmdServeSupervise(cfgPath string, port int) error {
	lockDir, err := supervisorLockDir(cfgPath)
	if err != nil {
		return err
	}
	lockPath := filepath.Join(lockDir, supervisorLockName)

	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	stopEvent, evErr := antigravity.ListenShutdownEvent(stopSignals)
	if evErr != nil {
		fmt.Fprintf(os.Stderr, "! Warning: could not create Windows shutdown event: %v\n", evErr)
	}
	defer stopEvent()

	release, err := filelock.Acquire(ctx, lockPath, 50*time.Millisecond)
	if err != nil {
		if errors.Is(err, filelock.ErrTimeout) {
			return nil
		}
		return fmt.Errorf("acquire supervisor lock %s: %w", lockPath, err)
	}
	defer release()

	stdout, stderr, closeLog := openSupervisorLogStreams()
	defer closeLog()

	exe, err := osExecutable()
	if err != nil {
		return err
	}
	childArgs := supervisorChildArgs(cfgPath, port)

	logf := func(format string, args ...any) {
		ts := time.Now().Format(time.RFC3339)
		_, _ = fmt.Fprintf(stderr, "%s "+format, append([]any{ts}, args...)...)
	}
	logf("[supervisor] starting (pid=%d, exe=%s, args=%v)\n", os.Getpid(), exe, childArgs)

	return superviseLoop(ctx, supervisorDeps{
		startChild: func() (supervisorChild, error) {
			return startSupervisorChild(exe, childArgs, stdout, stderr)
		},
		sleep: sleepWithContext,
		now:   time.Now,
		logf:  logf,
	})
}

type execSupervisorChild struct {
	cmd  *exec.Cmd
	done chan struct{}
}

func (c *execSupervisorChild) Wait() error {
	err := c.cmd.Wait()
	close(c.done)
	return err
}

func (c *execSupervisorChild) Stop(timeout time.Duration) {
	if c.cmd.Process == nil {
		return
	}
	stopChildProcess(c.cmd.Process, c.done, timeout)
}

func writeCloserNop(w io.Writer) func() {
	if c, ok := w.(io.Closer); ok {
		return func() { _ = c.Close() }
	}
	return func() {}
}
