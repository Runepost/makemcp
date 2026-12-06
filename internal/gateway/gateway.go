// Package gateway holds the transport-independent core: the set of exposed
// tools and the ordered checks that run before a target is executed.
package gateway

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/runepost/makemcp/internal/makefile"
	"github.com/runepost/makemcp/internal/pin"
	"github.com/runepost/makemcp/internal/runner"
	"github.com/runepost/makemcp/internal/sandbox"
)

// MaxConcurrent is the number of runs that may execute at once.
const MaxConcurrent = 2

// Config configures a Gateway.
type Config struct {
	Source          makefile.Source
	Pin             pin.Mode
	Store           pin.Store
	Sandbox         sandbox.Backend
	DefaultNetwork  string // "host" or "none"
	AllowUnenforced bool
	Logger          *slog.Logger
}

// Tool is a tagged target together with its effective policy.
type Tool struct {
	*makefile.Target
	Network    string // effective network policy: "host" or "none"
	Hidden     string // reason the tool is not exposed; empty when exposed
	Unenforced bool   // exposed although the sandbox cannot enforce its limits
}

// Info describes an exposed tool for tools/list.
type Info struct {
	Name        string
	Description string
	Schema      map[string]any
	Annotations map[string]any
}

type state struct {
	parsed *makefile.Parsed
	tools  []*Tool
	byName map[string]*Tool
}

// Gateway runs tagged targets.
type Gateway struct {
	cfg Config
	log *slog.Logger
	sem chan struct{}

	mu sync.RWMutex
	st *state

	// base is cancelled by Shutdown; every run's context is tied to it.
	base     context.Context
	stopRuns context.CancelFunc
	runMu    sync.Mutex
	closed   bool
	runs     sync.WaitGroup
}

// New loads and verifies the Makefile and builds the tool set.
func New(cfg Config) (*Gateway, error) {
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	if cfg.DefaultNetwork == "" {
		cfg.DefaultNetwork = "host"
	}
	g := &Gateway{cfg: cfg, log: cfg.Logger, sem: make(chan struct{}, MaxConcurrent)}
	g.base, g.stopRuns = context.WithCancel(context.Background())
	st, err := g.load()
	if err != nil {
		return nil, err
	}
	g.st = st
	return g, nil
}

// Shutdown refuses new runs, stops the ones in progress (SIGTERM to each
// process group, SIGKILL 5 seconds later) and waits for them to end or for ctx
// to expire.
func (g *Gateway) Shutdown(ctx context.Context) error {
	g.runMu.Lock()
	g.closed = true
	g.runMu.Unlock()
	g.stopRuns()

	done := make(chan struct{})
	go func() {
		g.runs.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("runs still in progress: %w", ctx.Err())
	}
}

// Reload re-reads the Makefile. On failure the previous tool set stays.
func (g *Gateway) Reload() error {
	st, err := g.load()
	if err != nil {
		return err
	}
	g.mu.Lock()
	g.st = st
	g.mu.Unlock()
	return nil
}

func (g *Gateway) load() (*state, error) {
	parsed, err := makefile.Load(g.cfg.Source)
	if err != nil {
		return nil, err
	}
	if parsed.HasErrors() {
		var b strings.Builder
		for _, p := range parsed.Problems {
			if p.Level == makefile.Error {
				fmt.Fprintf(&b, "\n  %s", p)
			}
		}
		return nil, fmt.Errorf("%s has errors (run makemcp check):%s", parsed.File, b.String())
	}
	if err := g.verifyAtLoad(parsed); err != nil {
		return nil, err
	}
	return g.buildState(parsed), nil
}

func (g *Gateway) verifyAtLoad(parsed *makefile.Parsed) error {
	switch g.cfg.Pin {
	case pin.Hash:
		rec, ok, err := g.cfg.Store.Get(parsed.File)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%s has not been approved; review it with `makemcp list` and run `makemcp approve`", parsed.File)
		}
		return pin.VerifyApproved(rec, parsed.Files)
	case pin.Committed:
		return pin.VerifyCommitted(parsed.Dir, parsed.Files)
	}
	return nil
}

// Describe builds the tool set for a parsed Makefile without loading a
// Gateway. check and list use it.
func Describe(parsed *makefile.Parsed, sb sandbox.Backend, defaultNetwork string, allowUnenforced bool) []*Tool {
	g := &Gateway{cfg: Config{Sandbox: sb, DefaultNetwork: defaultNetwork, AllowUnenforced: allowUnenforced}}
	if g.cfg.DefaultNetwork == "" {
		g.cfg.DefaultNetwork = "host"
	}
	return g.buildState(parsed).tools
}

func (g *Gateway) buildState(parsed *makefile.Parsed) *state {
	st := &state{parsed: parsed, byName: map[string]*Tool{}}
	for _, t := range parsed.Targets {
		tool := &Tool{Target: t, Network: t.Network}
		if tool.Network == "" {
			tool.Network = g.cfg.DefaultNetwork
		}
		noNet := tool.Network == "none"
		if (t.ReadOnly || noNet) && !g.cfg.Sandbox.Supports(t.ReadOnly, noNet) {
			if g.cfg.AllowUnenforced {
				tool.Unenforced = true
			} else {
				tool.Hidden = fmt.Sprintf("needs sandbox enforcement for %s, which the %q backend cannot provide (see --sandbox, --allow-unenforced)",
					limits(t.ReadOnly, noNet), g.cfg.Sandbox.Name())
			}
		}
		st.tools = append(st.tools, tool)
		if tool.Hidden == "" {
			st.byName[t.Name] = tool
		}
	}
	return st
}

func limits(readonly, noNet bool) string {
	var l []string
	if readonly {
		l = append(l, "mcp-readonly")
	}
	if noNet {
		l = append(l, "network none")
	}
	return strings.Join(l, " and ")
}

// AllTools returns every tagged tool, including hidden ones.
func (g *Gateway) AllTools() []*Tool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return append([]*Tool(nil), g.st.tools...)
}

// Tools returns the exposed tools in Makefile order.
func (g *Gateway) Tools() []Info {
	g.mu.RLock()
	defer g.mu.RUnlock()
	var out []Info
	for _, t := range g.st.tools {
		if t.Hidden != "" {
			continue
		}
		out = append(out, Info{
			Name:        t.Name,
			Description: t.Description,
			Schema:      t.InputSchema(),
			Annotations: map[string]any{
				"destructiveHint": t.Danger,
				"readOnlyHint":    t.ReadOnly,
				"openWorldHint":   t.Network != "none",
			},
		})
	}
	return out
}

// ConfirmFunc asks a human to confirm an action. It returns true only for an
// explicit yes.
type ConfirmFunc func(ctx context.Context, message string) (bool, error)

// Errors that callers may distinguish.
var (
	ErrUnknownTool = errors.New("unknown tool")
	ErrNoConfirm   = errors.New("this tool is destructive and requires human confirmation, but the client cannot ask (no elicitation support)")
	ErrDeclined    = errors.New("not confirmed: the human declined or did not answer")
	ErrBusy        = errors.New("busy: too many runs are already executing")
	ErrShutdown    = errors.New("makemcp is shutting down")
)

// Call runs the ordered checks of section 6 of the spec, then the target.
// A nil error with a nil Result is never returned.
func (g *Gateway) Call(ctx context.Context, caller, name string, args map[string]any, confirm ConfirmFunc) (res *runner.Result, err error) {
	start := time.Now()
	var logArgs []string
	defer func() {
		attrs := []any{"caller", caller, "tool", name, "args", strings.Join(logArgs, " "), "duration_ms", time.Since(start).Milliseconds()}
		switch {
		case err != nil:
			attrs = append(attrs, "status", "rejected", "error", err.Error())
		default:
			attrs = append(attrs, "status", "ran", "exit", res.ExitCode, "timed_out", res.TimedOut)
		}
		g.log.Info("call", attrs...)
	}()

	g.mu.RLock()
	st := g.st
	g.mu.RUnlock()

	// 2. Resolve.
	tool, ok := st.byName[name]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownTool, name)
	}

	// 3. Validate.
	values, err := tool.Prepare(args, st.parsed.Dir)
	if err != nil {
		return nil, err
	}
	for _, v := range values {
		logArgs = append(logArgs, fmt.Sprintf("%s=%q", v.Name, v.Value))
	}

	// 4. Confirm.
	if tool.Danger {
		if confirm == nil {
			return nil, ErrNoConfirm
		}
		yes, cerr := confirm(ctx, confirmMessage(tool, values))
		if cerr != nil {
			if errors.Is(cerr, ErrNoConfirm) {
				return nil, ErrNoConfirm
			}
			return nil, fmt.Errorf("%w (%w)", ErrDeclined, cerr)
		}
		if !yes {
			return nil, ErrDeclined
		}
	}

	// Concurrency limit: reject rather than queue.
	select {
	case g.sem <- struct{}{}:
		defer func() { <-g.sem }()
	default:
		return nil, ErrBusy
	}

	// 5. Verify the pin.
	if err := g.verifyPin(st); err != nil {
		return nil, err
	}

	// 6. Sandbox.
	noNet := tool.Network == "none"
	argv := []string{"make", "-C", st.parsed.Dir, "-f", st.parsed.File, tool.Name}
	if tool.Unenforced {
		g.log.Warn("running without enforcement of declared limits", "tool", name, "readonly", tool.ReadOnly, "network", tool.Network)
	}
	argv = g.cfg.Sandbox.Wrap(argv, st.parsed.Dir, tool.ReadOnly, noNet)

	// Register the run so Shutdown can stop it and wait for it.
	g.runMu.Lock()
	if g.closed {
		g.runMu.Unlock()
		return nil, ErrShutdown
	}
	g.runs.Add(1)
	g.runMu.Unlock()
	defer g.runs.Done()
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(g.base, cancel)()

	// 7-8. Run, with timeout.
	res, err = runner.Run(runCtx, runner.Spec{
		Argv:    argv,
		Dir:     st.parsed.Dir,
		Env:     buildEnv(os.Environ(), values),
		Timeout: tool.Timeout,
	})
	if err != nil {
		return nil, fmt.Errorf("cannot start make: %w", err)
	}
	return res, nil
}

func confirmMessage(t *Tool, values []makefile.Value) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Run destructive target %q?", t.Name)
	if t.Description != "" {
		fmt.Fprintf(&b, "\n%s", t.Description)
	}
	for _, v := range values {
		fmt.Fprintf(&b, "\n  %s=%s", v.Name, v.Value)
	}
	return b.String()
}

// verifyPin re-reads the pinned files and compares them with what was
// approved when the tool set was loaded.
func (g *Gateway) verifyPin(st *state) error {
	if g.cfg.Pin == pin.Working {
		return nil
	}
	cur, err := makefile.Load(g.cfg.Source)
	if err != nil {
		return fmt.Errorf("pin check failed: %w", err)
	}
	if d := pin.Changed(st.parsed.Files, cur.Files); len(d) > 0 {
		return fmt.Errorf("pin mismatch: %s changed since it was approved", strings.Join(d, ", "))
	}
	if g.cfg.Pin == pin.Committed {
		return pin.VerifyCommitted(cur.Dir, cur.Files)
	}
	return nil
}

// removedEnv are variables the child never inherits.
var removedEnv = map[string]bool{
	"MAKEMCP_TOKEN": true, "MAKEFILES": true, "MAKEFLAGS": true, "GNUMAKEFLAGS": true,
}

// buildEnv scrubs the inherited environment and adds the argument variables.
func buildEnv(base []string, values []makefile.Value) []string {
	override := map[string]bool{}
	for _, v := range values {
		override[v.Name] = true
	}
	env := make([]string, 0, len(base)+len(values))
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		if removedEnv[name] || override[name] {
			continue
		}
		env = append(env, kv)
	}
	for _, v := range values {
		env = append(env, v.Name+"="+v.Value)
	}
	return env
}
