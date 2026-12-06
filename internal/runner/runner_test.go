package runner

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func sh(script string, timeout time.Duration) Spec {
	return Spec{Argv: []string{"sh", "-c", script}, Dir: os.TempDir(), Env: os.Environ(), Timeout: timeout}
}

func TestRunCapturesOutputAndExit(t *testing.T) {
	r, err := Run(context.Background(), sh("echo out; echo err >&2; exit 3", 5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if r.ExitCode != 3 || strings.TrimSpace(r.Stdout) != "out" || strings.TrimSpace(r.Stderr) != "err" || r.TimedOut {
		t.Fatalf("%+v", r)
	}
}

func TestRunTruncatesKeepingTail(t *testing.T) {
	r, err := Run(context.Background(), sh("head -c 200000 /dev/zero | tr '\\0' a; echo END", 10*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if !r.Truncated || len(r.Stdout) != MaxOutput || !strings.HasSuffix(r.Stdout, "END\n") {
		t.Fatalf("truncated=%v len=%d", r.Truncated, len(r.Stdout))
	}
}

func TestRunTimeoutKillsProcessGroup(t *testing.T) {
	start := time.Now()
	r, err := Run(context.Background(), sh("echo partial; sleep 30 & sleep 30", 300*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	if !r.TimedOut || !strings.Contains(r.Stdout, "partial") {
		t.Fatalf("%+v", r)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatalf("took %v", time.Since(start))
	}
}

// running reports whether a process whose command line contains marker exists.
func running(marker string) bool {
	out, _ := exec.Command("pgrep", "-f", marker).Output()
	return len(strings.TrimSpace(string(out))) > 0
}

func TestRunStopsLeftoverProcesses(t *testing.T) {
	if _, err := exec.LookPath("pgrep"); err != nil {
		t.Skip("pgrep not installed")
	}
	cases := map[string]string{
		// The background child keeps stdout open, so Wait hits WaitDelay.
		"holds pipes": "sleep 31.4151 & echo started",
		// The background child detaches its output, so Wait returns at once.
		"detached": "sleep 31.4152 >/dev/null 2>&1 & echo started",
	}
	for name, script := range cases {
		t.Run(name, func(t *testing.T) {
			marker := strings.Fields(script)[1]
			defer exec.Command("pkill", "-f", "sleep "+marker).Run()

			r, err := Run(context.Background(), sh(script, 20*time.Second))
			if err != nil {
				t.Fatal(err)
			}
			if r.ExitCode != 0 || r.TimedOut || !strings.Contains(r.Stdout, "started") {
				t.Fatalf("a successful run with a background child must report exit 0: %+v", r)
			}
			if !strings.Contains(r.Stderr, "stopped background processes") {
				t.Errorf("stderr should say leftovers were stopped: %q", r.Stderr)
			}
			if running("sleep " + marker) {
				t.Error("the background child survived the run")
			}
		})
	}
}

func TestRunWithoutLeftoversHasNoNote(t *testing.T) {
	r, _ := Run(context.Background(), sh("echo plain", 5*time.Second))
	if r.Stderr != "" || r.ExitCode != 0 {
		t.Fatalf("%+v", r)
	}
}

func TestRunContextCancel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	r, err := Run(ctx, sh("sleep 30", time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if r.TimedOut || r.ExitCode == 0 {
		t.Fatalf("%+v", r)
	}
}

func TestRunStdinIsEmpty(t *testing.T) {
	r, _ := Run(context.Background(), sh("cat; echo done", 5*time.Second))
	if r.Stdout != "done\n" {
		t.Fatalf("%+v", r)
	}
}

func TestRunMissingBinary(t *testing.T) {
	if _, err := Run(context.Background(), Spec{Argv: []string{"definitely-not-a-binary"}, Timeout: time.Second}); err == nil {
		t.Fatal("want start error")
	}
}
