// Package runner starts a command in its own process group, enforces a
// deadline and captures bounded output.
package runner

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// MaxOutput is the number of bytes kept per output stream.
const MaxOutput = 64 << 10

// killGrace is the time between SIGTERM and SIGKILL.
const killGrace = 5 * time.Second

// Spec describes one run.
type Spec struct {
	Argv    []string
	Dir     string
	Env     []string
	Timeout time.Duration
}

// Result is the outcome of a run.
type Result struct {
	ExitCode   int    `json:"exit_code"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	DurationMS int64  `json:"duration_ms"`
	Truncated  bool   `json:"truncated"`
	TimedOut   bool   `json:"timed_out"`
}

// Run executes the command. The error is non-nil only when the command could
// not be started; a failing command is reported through the Result.
func Run(ctx context.Context, s Spec) (*Result, error) {
	if len(s.Argv) == 0 {
		return nil, errors.New("empty command")
	}
	cmd := exec.Command(s.Argv[0], s.Argv[1:]...)
	cmd.Dir = s.Dir
	cmd.Env = s.Env
	cmd.Stdin = nil // /dev/null
	cmd.WaitDelay = 2 * time.Second
	setProcessGroup(cmd)

	stdout, stderr := &tail{max: MaxOutput}, &tail{max: MaxOutput}
	cmd.Stdout, cmd.Stderr = stdout, stderr

	start := time.Now()
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	done := make(chan struct{})
	var timedOut bool
	var mu sync.Mutex
	go func() {
		timer := time.NewTimer(s.Timeout)
		defer timer.Stop()
		select {
		case <-done:
			return
		case <-timer.C:
			mu.Lock()
			timedOut = true
			mu.Unlock()
		case <-ctx.Done():
		}
		terminate(cmd, done)
	}()

	// Wait returns once make has exited and its output pipes are closed, or
	// WaitDelay after make exited if a background process still holds them.
	err := cmd.Wait()
	close(done)
	leftover := stopLeftovers(cmd)

	res := &Result{
		Stdout:     stdout.String(),
		Stderr:     stderr.String(),
		DurationMS: time.Since(start).Milliseconds(),
		Truncated:  stdout.truncated || stderr.truncated,
	}
	mu.Lock()
	res.TimedOut = timedOut
	mu.Unlock()

	// The exit status is make's, whether or not background processes held the
	// pipes open (Wait then reports exec.ErrWaitDelay instead of success).
	if cmd.ProcessState != nil {
		res.ExitCode = cmd.ProcessState.ExitCode()
	} else {
		res.ExitCode = -1
		res.Stderr = appendLine(res.Stderr, "makemcp: "+err.Error())
	}
	if leftover {
		res.Stderr = appendLine(res.Stderr, "makemcp: stopped background processes the target left running")
	}
	return res, nil
}

// leftoverGrace is how long processes left behind by a finished run get to
// exit after SIGTERM before they are killed.
const leftoverGrace = time.Second

// stopLeftovers stops processes that the command left running in its process
// group, so they cannot outlive the run's timeout or the concurrency limit.
// It reports whether there were any.
func stopLeftovers(cmd *exec.Cmd) bool {
	if !groupAlive(cmd) {
		return false
	}
	signalGroup(cmd, false)
	deadline := time.Now().Add(leftoverGrace)
	for time.Now().Before(deadline) {
		if !groupAlive(cmd) {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	signalGroup(cmd, true)
	return true
}

func appendLine(s, line string) string {
	if s != "" && !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	return s + line + "\n"
}

// terminate sends SIGTERM to the process group, then SIGKILL after the grace
// period unless the process has exited by then.
func terminate(cmd *exec.Cmd, done <-chan struct{}) {
	signalGroup(cmd, false)
	select {
	case <-done:
	case <-time.After(killGrace):
		signalGroup(cmd, true)
	}
}

// tail keeps the last max bytes written to it.
type tail struct {
	mu        sync.Mutex
	max       int
	buf       []byte
	truncated bool
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.max; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
		t.truncated = true
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.ToValidUTF8(string(t.buf), "�")
}
