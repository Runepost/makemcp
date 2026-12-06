package runner

import (
	"context"
	"os"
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
