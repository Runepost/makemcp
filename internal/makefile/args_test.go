package makefile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mustArg(t *testing.T, spec string) *Arg {
	t.Helper()
	a, err := parseArgSpec(spec)
	if err != nil {
		t.Fatalf("parseArgSpec(%q): %v", spec, err)
	}
	return a
}

func TestValidate(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	str := mustArg(t, `S string /[a-z\/-]{1,10}/`)
	num := mustArg(t, `N int -5..5`)
	en := mustArg(t, `E enum a,b,--flag`)
	bl := mustArg(t, `B bool`)
	pa := mustArg(t, `P path`)

	cases := []struct {
		name string
		a    *Arg
		v    any
		want string // "" = ok with out; otherwise error substring
		out  string
	}{
		{"string ok", str, "abc/d", "", "abc/d"},
		{"string no match", str, "ABC", "does not match", ""},
		{"string too long for pattern", str, "abcdefghijk", "does not match", ""},
		{"string dollar", mustArg(t, `X string /.{1,10}/`), "a$b", "forbidden", ""},
		{"string newline", mustArg(t, `X string /.{1,10}/`), "a\nb", "forbidden", ""},
		{"string leading dash", mustArg(t, `X string /.{1,10}/`), "-rf", "start with '-'", ""},
		{"string not a string", str, 3, "must be a string", ""},
		{"string over 1024", mustArg(t, `X string /a+/`), strings.Repeat("a", 1025), "longer than", ""},
		{"int ok", num, json.Number("-5"), "", "-5"},
		{"int float whole", num, float64(3), "", "3"},
		{"int out of range", num, int64(6), "outside the range", ""},
		{"int fractional", num, 1.5, "integer", ""},
		{"int string", num, "3", "integer", ""},
		{"enum ok", en, "--flag", "", "--flag"},
		{"enum bad", en, "c", "not one of", ""},
		{"bool true", bl, true, "", "1"},
		{"bool false", bl, false, "", ""},
		{"bool string", bl, "false", "boolean", ""},
		{"path ok", pa, "sub/file.txt", "", "./sub/file.txt"},
		{"path cleaned", pa, "a/./b", "", "./a/b"},
		{"path absolute", pa, "/etc/passwd", "relative", ""},
		{"path dotdot", pa, "a/../../x", "'..'", ""},
		{"path leading dash", pa, "-x", "start with '-'", ""},
		{"path empty", pa, "", "empty", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := c.a.Validate(c.v, dir)
			if c.want == "" {
				if err != nil || got != c.out {
					t.Fatalf("got %q, %v; want %q", got, err, c.out)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %q, %v; want error containing %q", got, err, c.want)
			}
		})
	}
}

func TestPathSymlinkEscape(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	outside, _ := filepath.EvalSymlinks(t.TempDir())
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Skip("symlinks unavailable")
	}
	a := mustArg(t, `P path`)
	for _, v := range []string{"link", "link/x/y"} {
		if _, err := a.Validate(v, dir); err == nil || !strings.Contains(err.Error(), "outside") {
			t.Errorf("%q: want escape error, got %v", v, err)
		}
	}
	if _, err := a.Validate("not/yet/created", dir); err != nil {
		t.Errorf("new path inside project must be fine: %v", err)
	}
}

func TestPathDanglingSymlink(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	outside, _ := filepath.EvalSymlinks(t.TempDir())
	a := mustArg(t, `P path`)

	// A link to a file that does not exist yet, outside the project.
	if err := os.Symlink(filepath.Join(outside, "not-yet"), filepath.Join(dir, "out")); err != nil {
		t.Skip("symlinks unavailable")
	}
	for _, v := range []string{"out", "out/sub/file"} {
		if _, err := a.Validate(v, dir); err == nil || !strings.Contains(err.Error(), "outside") {
			t.Errorf("%q: want escape error, got %v", v, err)
		}
	}

	// A relative dangling link that stays inside the project is fine.
	os.Symlink("later/target", filepath.Join(dir, "in"))
	if _, err := a.Validate("in", dir); err != nil {
		t.Errorf("dangling link inside the project: %v", err)
	}

	// A chain: inside -> dangling link -> outside.
	os.Symlink(filepath.Join(outside, "x"), filepath.Join(dir, "hop2"))
	os.Symlink("hop2", filepath.Join(dir, "hop1"))
	if _, err := a.Validate("hop1/y", dir); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Errorf("chained escape: %v", err)
	}

	// A loop must not hang.
	os.Symlink("loop-b", filepath.Join(dir, "loop-a"))
	os.Symlink("loop-a", filepath.Join(dir, "loop-b"))
	if _, err := a.Validate("loop-a", dir); err == nil {
		t.Error("symlink loop must be rejected")
	}
}

func TestParseArgSpecForms(t *testing.T) {
	a := mustArg(t, `S string /a\/b -- c/ optional -- has -- dashes / and slash`)
	if a.Pattern != `a\/b -- c` || !a.Optional || a.Description != "has -- dashes / and slash" {
		t.Fatalf("got %+v", a)
	}
	for _, bad := range []string{
		"", "lower int 1..2", "N", "N float", "N int", "N int 5..1", "N string abc",
		"N string /abc", "N enum", "N enum a,,b", "N enum a,a", "N bool maybe", "N int 1..2 default=",
		"MAKEFLAGS string /x/", "MAKEMCP_X string /x/", "DYLD_FOO string /x/",
	} {
		if _, err := parseArgSpec(bad); err == nil {
			t.Errorf("parseArgSpec(%q) should fail", bad)
		}
	}
}

func TestPrepare(t *testing.T) {
	p, dir := load(t, specExample)
	test := p.Targets[0]

	vals, err := test.Prepare(map[string]any{}, dir)
	if err != nil || len(vals) != 1 || vals[0] != (Value{"SUITE", "unit"}) {
		t.Fatalf("defaults: %v %v", vals, err)
	}
	vals, err = test.Prepare(map[string]any{"FILTER": "Foo::bar", "SUITE": "integration"}, dir)
	if err != nil || len(vals) != 2 {
		t.Fatalf("got %v %v", vals, err)
	}
	if _, err := test.Prepare(map[string]any{"NOPE": 1}, dir); err == nil || !strings.Contains(err.Error(), "unknown argument") {
		t.Errorf("unknown arg: %v", err)
	}
	if _, err := test.Prepare(map[string]any{"FILTER": "-x"}, dir); err == nil {
		t.Error("leading dash must fail")
	}
	rb := p.Targets[1]
	if _, err := rb.Prepare(map[string]any{"STEPS": int64(9)}, dir); err == nil {
		t.Error("out of range must fail")
	}

	p2, dir2 := load(t, ".PHONY: a\n## mcp: x\n## mcp-arg: N int 1..3\na:\n\t@true\n")
	if _, err := p2.Targets[0].Prepare(nil, dir2); err == nil || !strings.Contains(err.Error(), "missing required argument N") {
		t.Errorf("missing required: %v", err)
	}
}
