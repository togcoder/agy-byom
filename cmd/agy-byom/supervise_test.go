package main

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestNextSupervisorBackoff(t *testing.T) {
	cases := []struct {
		name    string
		current time.Duration
		ran     time.Duration
		want    time.Duration
	}{
		{"initial doubles", 500 * time.Millisecond, 1 * time.Second, 1 * time.Second},
		{"doubles to 2s", 1 * time.Second, 2 * time.Second, 2 * time.Second},
		{"doubles to 4s", 2 * time.Second, 5 * time.Second, 4 * time.Second},
		{"caps at 5s", 4 * time.Second, 1 * time.Second, 5 * time.Second},
		{"stays capped at 5s", 5 * time.Second, 1 * time.Second, 5 * time.Second},
		{"resets after 30s healthy", 5 * time.Second, 30 * time.Second, 500 * time.Millisecond},
		{"resets after >30s healthy", 4 * time.Second, 2 * time.Minute, 500 * time.Millisecond},
		{"zero current starts at min", 0, 0, 500 * time.Millisecond},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := nextSupervisorBackoff(tc.current, tc.ran); got != tc.want {
				t.Fatalf("nextSupervisorBackoff(%s, %s) = %s, want %s", tc.current, tc.ran, got, tc.want)
			}
		})
	}
}

func TestSupervisorChildArgs(t *testing.T) {
	if got := supervisorChildArgs("", 0); !reflect.DeepEqual(got, []string{"serve"}) {
		t.Fatalf("got %#v", got)
	}
	want := []string{"serve", "--config", "/tmp/c.json", "--port", "25000"}
	if got := supervisorChildArgs("/tmp/c.json", 25000); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestSupervisorLockDir(t *testing.T) {
	got, err := supervisorLockDir(filepath.Join("some", "dir", "config.json"))
	if err != nil {
		t.Fatalf("supervisorLockDir: %v", err)
	}
	want, _ := filepath.Abs(filepath.Join("some", "dir"))
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

type fakeChild struct {
	waitErr error
	waitCh  chan struct{}
	stopped bool
}

func (c *fakeChild) Wait() error {
	if c.waitCh != nil {
		<-c.waitCh
	}
	return c.waitErr
}

func (c *fakeChild) Stop(time.Duration) {
	c.stopped = true
	if c.waitCh != nil {
		close(c.waitCh)
	}
}

func TestSuperviseLoopCleanExitStopsSupervisor(t *testing.T) {
	starts := 0
	err := superviseLoop(context.Background(), supervisorDeps{
		startChild: func() (supervisorChild, error) {
			starts++
			return &fakeChild{waitErr: nil}, nil
		},
		sleep: func(context.Context, time.Duration) bool { return true },
	})
	if err != nil {
		t.Fatalf("superviseLoop: %v", err)
	}
	if starts != 1 {
		t.Fatalf("starts = %d, want 1", starts)
	}
}

func TestSuperviseLoopRestartsWithBackoffAndResetsAfterHealthy(t *testing.T) {
	now := time.Unix(1000, 0)
	runDurations := []time.Duration{
		1 * time.Second,
		1 * time.Second,
		35 * time.Second, // healthy run -> resets backoff
		1 * time.Second,
		0, // final clean exit
	}
	idx := 0
	var sleeps []time.Duration

	err := superviseLoop(context.Background(), supervisorDeps{
		now: func() time.Time { return now },
		startChild: func() (supervisorChild, error) {
			d := runDurations[idx]
			idx++
			now = now.Add(d)
			if idx == len(runDurations) {
				return &fakeChild{waitErr: nil}, nil
			}
			return &fakeChild{waitErr: errors.New("boom")}, nil
		},
		sleep: func(_ context.Context, d time.Duration) bool {
			sleeps = append(sleeps, d)
			return true
		},
	})
	if err != nil {
		t.Fatalf("superviseLoop: %v", err)
	}
	wantSleeps := []time.Duration{
		500 * time.Millisecond,
		1 * time.Second,
		500 * time.Millisecond, // reset after 35s healthy run
		1 * time.Second,
	}
	if !reflect.DeepEqual(sleeps, wantSleeps) {
		t.Fatalf("sleeps = %v, want %v", sleeps, wantSleeps)
	}
}

func TestSuperviseLoopContextCancelStopsChildGracefully(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	child := &fakeChild{waitCh: make(chan struct{})}
	started := make(chan struct{})

	done := make(chan error, 1)
	go func() {
		done <- superviseLoop(ctx, supervisorDeps{
			startChild: func() (supervisorChild, error) {
				close(started)
				return child, nil
			},
			sleep: sleepWithContext,
		})
	}()

	<-started
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("superviseLoop: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for superviseLoop to stop")
	}
	if !child.stopped {
		t.Fatal("expected child.Stop to be called on context cancellation")
	}
}
