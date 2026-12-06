// Package sandbox wraps a command so that the mcp-network and mcp-readonly
// declarations are enforced rather than merely declared.
package sandbox

import (
	"fmt"
	"os/exec"
	"runtime"
)

// Backend enforces network and read-only declarations.
type Backend interface {
	// Name identifies the backend in logs and messages.
	Name() string
	// Supports reports whether the backend can enforce the requested limits.
	Supports(readonly, noNetwork bool) bool
	// Wrap returns the argv to execute in place of argv.
	Wrap(argv []string, projectDir string, readonly, noNetwork bool) []string
}

// Select resolves a --sandbox value: auto, bwrap or none.
func Select(kind string) (Backend, error) {
	switch kind {
	case "none":
		return none{}, nil
	case "bwrap":
		return newBwrap()
	case "auto":
		if runtime.GOOS == "linux" {
			if b, err := newBwrap(); err == nil {
				return b, nil
			}
		}
		return none{}, nil
	}
	return nil, fmt.Errorf("invalid --sandbox %q (use auto, bwrap or none)", kind)
}

// none enforces nothing, so it only "supports" runs that need no limits.
type none struct{}

func (none) Name() string                           { return "none" }
func (none) Supports(readonly, noNetwork bool) bool { return !readonly && !noNetwork }
func (none) Wrap(argv []string, _ string, _, _ bool) []string {
	return argv
}

type bwrap struct{ path string }

func newBwrap() (Backend, error) {
	p, err := exec.LookPath("bwrap")
	if err != nil {
		return nil, fmt.Errorf("--sandbox bwrap: bubblewrap (bwrap) not found in PATH")
	}
	return bwrap{path: p}, nil
}

func (bwrap) Name() string                           { return "bwrap" }
func (bwrap) Supports(readonly, noNetwork bool) bool { return true }

func (b bwrap) Wrap(argv []string, projectDir string, readonly, noNetwork bool) []string {
	out := []string{b.path, "--bind", "/", "/", "--dev", "/dev", "--die-with-parent"}
	if readonly {
		out = append(out, "--ro-bind", projectDir, projectDir)
	}
	if noNetwork {
		out = append(out, "--unshare-net")
	}
	out = append(out, "--")
	return append(out, argv...)
}
