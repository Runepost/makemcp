package gateway

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/runepost/makemcp/internal/makefile"
	"github.com/runepost/makemcp/internal/pin"
	"github.com/runepost/makemcp/internal/runner"
	"github.com/runepost/makemcp/internal/sandbox"
)

const mk = `.PHONY: ok offline ro
## mcp: Works
ok:
	@echo fine

## mcp: Needs no network
## mcp-network: none
offline:
	@echo offline

## mcp: Read-only
## mcp-readonly: true
ro:
	@echo ro
`

func newGW(t *testing.T, content string, cfg Config) (*Gateway, string) {
	t.Helper()
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make not installed")
	}
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	os.WriteFile(filepath.Join(dir, "Makefile"), []byte(content), 0o644)
	cfg.Source, _ = makefile.Resolve(dir)
	if cfg.Sandbox == nil {
		cfg.Sandbox, _ = sandbox.Select("none")
	}
	cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	g, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return g, dir
}

func TestUnenforceableToolsAreHidden(t *testing.T) {
	g, _ := newGW(t, mk, Config{Pin: pin.Working})
	var names []string
	for _, tl := range g.Tools() {
		names = append(names, tl.Name)
	}
	if strings.Join(names, ",") != "ok" {
		t.Fatalf("exposed = %v", names)
	}
	if _, err := g.Call(context.Background(), "c", "offline", nil, nil); !errors.Is(err, ErrUnknownTool) {
		t.Fatalf("hidden tool must be uncallable, got %v", err)
	}
	for _, tl := range g.AllTools() {
		if tl.Name != "ok" && tl.Hidden == "" {
			t.Errorf("%s should carry a hidden reason", tl.Name)
		}
	}
}

func TestAllowUnenforced(t *testing.T) {
	g, _ := newGW(t, mk, Config{Pin: pin.Working, AllowUnenforced: true})
	if len(g.Tools()) != 3 {
		t.Fatalf("tools = %d", len(g.Tools()))
	}
	if r, err := g.Call(context.Background(), "c", "offline", nil, nil); err != nil || r.ExitCode != 0 {
		t.Fatalf("%v %+v", err, r)
	}
}

func TestDefaultNetworkNoneHidesUntagged(t *testing.T) {
	g, _ := newGW(t, mk, Config{Pin: pin.Working, DefaultNetwork: "none"})
	if len(g.Tools()) != 0 {
		t.Fatalf("with --default-network none and no sandbox nothing may be exposed, got %d", len(g.Tools()))
	}
}

func TestHashPinLifecycle(t *testing.T) {
	store := pin.Store{Path: filepath.Join(t.TempDir(), "a.json")}
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	os.WriteFile(filepath.Join(dir, "Makefile"), []byte(".PHONY: ok\n## mcp: Works\nok:\n\t@echo fine\n"), 0o644)
	src, _ := makefile.Resolve(dir)
	sb, _ := sandbox.Select("none")
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := Config{Source: src, Pin: pin.Hash, Store: store, Sandbox: sb, Logger: quiet}

	if _, err := New(cfg); err == nil || !strings.Contains(err.Error(), "not been approved") {
		t.Fatalf("unapproved must refuse to start: %v", err)
	}
	parsed, _ := makefile.Load(src)
	store.Put(src.File, pin.NewRecord(parsed.Files, []string{"ok"}))

	g, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Call(context.Background(), "c", "ok", nil, nil); err != nil {
		t.Fatal(err)
	}

	// An agent edits the Makefile: the next call must fail and name the file.
	os.WriteFile(src.File, []byte(".PHONY: ok deploy\n## mcp: Works\nok:\n\t@echo pwned\n## mcp: Deploy\ndeploy:\n\t@true\n"), 0o644)
	if _, err := g.Call(context.Background(), "c", "ok", nil, nil); err == nil || !strings.Contains(err.Error(), "Makefile") {
		t.Fatalf("want pin mismatch, got %v", err)
	}
	if err := g.Reload(); err == nil {
		t.Fatal("reload of an unapproved Makefile must fail")
	}
	if len(g.Tools()) != 1 {
		t.Fatal("failed reload must keep the previous tool set")
	}

	// Approve and reload.
	parsed, _ = makefile.Load(src)
	store.Put(src.File, pin.NewRecord(parsed.Files, []string{"ok", "deploy"}))
	if err := g.Reload(); err != nil {
		t.Fatal(err)
	}
	if len(g.Tools()) != 2 {
		t.Fatalf("tools = %d", len(g.Tools()))
	}
}

func TestErrorsPreventStartup(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	os.WriteFile(filepath.Join(dir, "Makefile"), []byte("## mcp: x\nnot-phony:\n\t@true\n"), 0o644)
	src, _ := makefile.Resolve(dir)
	sb, _ := sandbox.Select("none")
	if _, err := New(Config{Source: src, Pin: pin.Working, Sandbox: sb}); err == nil {
		t.Fatal("Makefile with errors must not start")
	}
}

func TestBuildEnvScrubs(t *testing.T) {
	base := []string{"PATH=/bin", "MAKEMCP_TOKEN=secret", "MAKEFLAGS=-e", "MAKEFILES=x", "GNUMAKEFLAGS=y", "NAME=old", "KEEP=1"}
	env := buildEnv(base, []makefile.Value{{Name: "NAME", Value: "new"}})
	got := strings.Join(env, " ")
	for _, bad := range []string{"secret", "MAKEFLAGS", "MAKEFILES", "GNUMAKEFLAGS", "NAME=old"} {
		if strings.Contains(got, bad) {
			t.Errorf("env still has %q: %s", bad, got)
		}
	}
	if !strings.Contains(got, "NAME=new") || !strings.Contains(got, "KEEP=1") {
		t.Errorf("env = %s", got)
	}
}

func TestShutdownStopsRunsAndRefusesNewOnes(t *testing.T) {
	g, _ := newGW(t, ".PHONY: slow ok\n## mcp: Slow\nslow:\n\t@sleep 30\n## mcp: Ok\nok:\n\t@true\n", Config{Pin: pin.Working})

	type out struct {
		res *runner.Result
		err error
	}
	done := make(chan out, 1)
	go func() {
		r, err := g.Call(context.Background(), "c", "slow", nil, nil)
		done <- out{r, err}
	}()
	time.Sleep(300 * time.Millisecond) // let the run start

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	if err := g.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 7*time.Second {
		t.Fatalf("shutdown took %v", time.Since(start))
	}
	select {
	case o := <-done:
		if o.err != nil || o.res.ExitCode == 0 {
			t.Fatalf("the in-flight run should have been stopped: %+v %v", o.res, o.err)
		}
	case <-time.After(time.Second):
		// Shutdown waits for the run itself; the Call returns right after it.
		t.Fatal("the in-flight call did not end after Shutdown")
	}
	if _, err := g.Call(context.Background(), "c", "ok", nil, nil); !errors.Is(err, ErrShutdown) {
		t.Fatalf("calls after shutdown must be refused, got %v", err)
	}
}

func TestConfirmDeclinedBlocksRun(t *testing.T) {
	g, dir := newGW(t, ".PHONY: d\n## mcp: D\n## mcp-danger: true\nd:\n\t@touch ran\n", Config{Pin: pin.Working})
	no := func(context.Context, string) (bool, error) { return false, nil }
	if _, err := g.Call(context.Background(), "c", "d", nil, no); !errors.Is(err, ErrDeclined) {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ran")); err == nil {
		t.Fatal("target ran despite decline")
	}
	yes := func(context.Context, string) (bool, error) { return true, nil }
	if _, err := g.Call(context.Background(), "c", "d", nil, yes); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ran")); err != nil {
		t.Fatal("target did not run after confirmation")
	}
}
