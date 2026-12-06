package main

import (
	"bytes"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseArgsAllowsPathAnywhere(t *testing.T) {
	for _, args := range [][]string{
		{"dir", "--port", "1234", "--allow-origin", "a", "--allow-origin=b"},
		{"--port", "1234", "dir", "--allow-origin", "a", "--allow-origin=b"},
		{"--port=1234", "--allow-origin", "a", "--allow-origin", "b", "dir"},
	} {
		o := &options{}
		path, err := parseArgs(o.flagSet(io.Discard), args)
		if err != nil || path != "dir" || o.port != 1234 || strings.Join(o.allowOrigins, ",") != "a,b" {
			t.Errorf("%v: path=%q port=%d origins=%v err=%v", args, path, o.port, o.allowOrigins, err)
		}
	}
	o := &options{}
	if _, err := parseArgs(o.flagSet(io.Discard), []string{"a", "b"}); err == nil {
		t.Error("two paths must fail")
	}
	if _, err := parseArgs(o.flagSet(io.Discard), []string{"--nope", "a"}); err == nil || errors.Is(err, flag.ErrHelp) {
		t.Error("unknown flag must fail")
	}
}

func TestIsLoopback(t *testing.T) {
	for bind, want := range map[string]bool{
		"127.0.0.1": true, "::1": true, "[::1]": true, "localhost": true,
		"0.0.0.0": false, "::": false, "": false, "192.168.1.5": false,
	} {
		if got := isLoopback(bind); got != want {
			t.Errorf("isLoopback(%q) = %v", bind, got)
		}
	}
}

func TestCheckAndListCommands(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "Makefile"), []byte(".PHONY: a\n## mcp: Alpha\na:\n\t@true\n"), 0o644)
	var out bytes.Buffer
	if err := run([]string{"check", dir}, &out, io.Discard); err != nil || !strings.Contains(out.String(), "ok: 1") {
		t.Fatalf("check: %v %s", err, out.String())
	}
	out.Reset()
	if err := run([]string{"list", dir}, &out, io.Discard); err != nil || !strings.Contains(out.String(), "Alpha") {
		t.Fatalf("list: %v %s", err, out.String())
	}

	os.WriteFile(filepath.Join(dir, "Makefile"), []byte("## mcp: Alpha\na:\n\t@true\n"), 0o644)
	out.Reset()
	if err := run([]string{"check", dir}, &out, io.Discard); err == nil || !strings.Contains(out.String(), "error") {
		t.Fatalf("check must fail: %v %s", err, out.String())
	}
}

func TestApproveRequiresConfirmation(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "Makefile"), []byte(".PHONY: a\n## mcp: Alpha\na:\n\t@true\n"), 0o644)
	o := &options{sandbox: "none", defaultNetwork: "host"}
	var out bytes.Buffer
	if err := runApprove(o, dir, strings.NewReader("n\n"), &out); err == nil {
		t.Fatal("declined approval must fail")
	}
	if err := runApprove(o, dir, strings.NewReader("y\n"), &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	out.Reset()
	if err := runApprove(o, dir, strings.NewReader("y\n"), &out); err != nil || !strings.Contains(out.String(), "already approved") {
		t.Fatalf("%v\n%s", err, out.String())
	}
}
