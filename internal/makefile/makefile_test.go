package makefile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func load(t *testing.T, content string) (*Parsed, string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, "Makefile", content)
	src, err := Resolve(dir)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Load(src)
	if err != nil {
		t.Fatal(err)
	}
	return p, dir
}

func errorsOf(p *Parsed) string {
	var b strings.Builder
	for _, pr := range p.Problems {
		b.WriteString(pr.String() + "\n")
	}
	return b.String()
}

const specExample = `.PHONY: test rollback

## mcp: Run tests, optionally filtered
## mcp-arg: FILTER string /[A-Za-z0-9_][A-Za-z0-9_:.\/-]{0,99}/ optional -- Test name filter
## mcp-arg: SUITE enum unit,integration default=unit -- Which test suite to run
## mcp-timeout: 600
test:
	docker compose run --rm app vendor/bin/phpunit --testsuite "$$SUITE" $${FILTER:+--filter "$$FILTER"}

## mcp: Roll back migrations
## mcp-arg: STEPS int 1..5 default=1 -- Number of migrations to roll back
## mcp-danger: true
rollback:
	docker compose run --rm app php artisan migrate:rollback --step="$$STEPS"
`

func TestParseSpecExample(t *testing.T) {
	p, _ := load(t, specExample)
	if len(p.Problems) != 0 {
		t.Fatalf("unexpected problems:\n%s", errorsOf(p))
	}
	if len(p.Targets) != 2 {
		t.Fatalf("targets = %d, want 2", len(p.Targets))
	}
	test := p.Targets[0]
	if test.Name != "test" || test.Timeout.Seconds() != 600 || len(test.Args) != 2 {
		t.Fatalf("bad target: %+v", test)
	}
	f := test.Args[0]
	if f.Type != TypeString || f.Pattern != `[A-Za-z0-9_][A-Za-z0-9_:.\/-]{0,99}` || !f.Optional || f.Description != "Test name filter" {
		t.Fatalf("bad FILTER: %+v", f)
	}
	s := test.Args[1]
	if s.Default == nil || *s.Default != "unit" || len(s.Enum) != 2 {
		t.Fatalf("bad SUITE: %+v", s)
	}
	if !p.Targets[1].Danger || p.Targets[1].Args[0].Max != 5 {
		t.Fatalf("bad rollback: %+v", p.Targets[1])
	}
}

func TestInputSchema(t *testing.T) {
	p, _ := load(t, specExample)
	sch := p.Targets[0].InputSchema()
	props := sch["properties"].(map[string]any)
	if got := props["FILTER"].(map[string]any)["pattern"]; got != `^(?:[A-Za-z0-9_][A-Za-z0-9_:.\/-]{0,99})$` {
		t.Errorf("pattern = %v", got)
	}
	if got := props["SUITE"].(map[string]any)["default"]; got != "unit" {
		t.Errorf("default = %v", got)
	}
	if req := sch["required"].([]string); len(req) != 0 {
		t.Errorf("required = %v", req)
	}
	if sch["additionalProperties"] != false {
		t.Error("additionalProperties must be false")
	}
}

func TestParseProblems(t *testing.T) {
	cases := []struct{ name, mk, want string }{
		{"not phony", "## mcp: x\nfoo:\n\t@true\n", "not listed in .PHONY"},
		{"multi target", ".PHONY: a b\n## mcp: x\na b:\n\t@true\n", "multi-target"},
		{"pattern", ".PHONY: a\n## mcp: x\n%.o:\n\t@true\n", "pattern rules"},
		{"double colon", ".PHONY: a\n## mcp: x\na::\n\t@true\n", "double-colon"},
		{"computed", ".PHONY: a\n## mcp: x\n$(N):\n\t@true\n", "computed"},
		{"bad name", ".PHONY: Foo\n## mcp: x\nFoo:\n\t@true\n", "must match"},
		{"no mcp tag", ".PHONY: a\n## mcp-timeout: 5\na:\n\t@true\n", "without an `## mcp:` line"},
		{"legacy args", ".PHONY: a\n## mcp: x\n## mcp-args: A\na:\n\t@true\n", "mcp-args was removed"},
		{"blank breaks block", ".PHONY: a\n## mcp: x\n\na:\n\t@true\n", "blank line"},
		{"in conditional", ".PHONY: a\nifeq (1,1)\n## mcp: x\na:\n\t@true\nendif\n", "conditional"},
		{"in define", ".PHONY: a\ndefine D\n## mcp: x\na:\n\t@true\nendef\n", "define"},
		{"reserved name", ".PHONY: a\n## mcp: x\n## mcp-arg: PATH string /x/\na:\n\t@true\n", "reserved"},
		{"reserved prefix", ".PHONY: a\n## mcp: x\n## mcp-arg: LC_ALL string /x/\na:\n\t@true\n", "reserved"},
		{"bad default", ".PHONY: a\n## mcp: x\n## mcp-arg: N int 1..3 default=9\na:\n\t@true\n", "invalid default"},
		{"bad regex", ".PHONY: a\n## mcp: x\n## mcp-arg: S string /(?=x)/\na:\n\t@true\n", "invalid pattern"},
		{"timeout too big", ".PHONY: a\n## mcp: x\n## mcp-timeout: 99999\na:\n\t@true\n", "mcp-timeout"},
		{"network allowlist", ".PHONY: a\n## mcp: x\n## mcp-network: example.com\na:\n\t@true\n", "mcp-network"},
		{"duplicate target", ".PHONY: a\n## mcp: x\na:\n\t@true\n## mcp: y\na:\n\t@true\n", "declared twice"},
		{"make var", ".PHONY: a\n## mcp: x\n## mcp-arg: N int 1..3\na:\n\t@echo $(N)\n", "expands the argument inside make"},
		{"make var in shell function", ".PHONY: a\n## mcp: x\n## mcp-arg: N int 1..3\na:\n\t@true\nX := $(shell echo $(N))\n", "$(N) expands"},
		{"make var braced", ".PHONY: a\n## mcp: x\n## mcp-arg: N int 1..3\na:\n\t@true\nX := ${N}\n", "$(N) expands"},
		{"make substitution ref", ".PHONY: a\n## mcp: x\n## mcp-arg: N int 1..3\na:\n\t@true\nX := $(N:1=2)\n", "$(N) expands"},
		{"make var in conditional", ".PHONY: a\n## mcp: x\n## mcp-arg: N int 1..3\na:\n\t@true\nifeq ($(N),1)\nendif\n", "$(N) expands"},
		{"make var in prerequisite", ".PHONY: a\n## mcp: x\n## mcp-arg: N int 1..3\na: $(N)\n\t@true\n", "$(N) expands"},
		{"make var in inline recipe", ".PHONY: a\n## mcp: x\n## mcp-arg: N int 1..3\na: ; echo $(N)\n", "$(N) expands"},
		{"single-letter make var", ".PHONY: a\n## mcp: x\n## mcp-arg: N int 1..3\na:\n\t@echo $N\n", "$(N) expands"},
		{"reserved GNUMAKEFLAGS", ".PHONY: a\n## mcp: x\n## mcp-arg: GNUMAKEFLAGS string /[a-z]{1,3}/\na:\n\t@true\n", "reserved"},
		{"include var", "include $(X)\n", "literal path"},
		{"include outside", "include ../x.mk\n", "outside the project"},
		{"include missing", "include nope.mk\n", "does not exist"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, _ := load(t, c.mk)
			if !p.HasErrors() || !strings.Contains(errorsOf(p), c.want) {
				t.Fatalf("want error containing %q, got:\n%s", c.want, errorsOf(p))
			}
		})
	}
}

func TestLintWarnings(t *testing.T) {
	p, _ := load(t, ".PHONY: a\n## mcp: x\n## mcp-arg: N string /[a-z]+/\na:\n\t@echo $$N\n")
	if p.HasErrors() || !strings.Contains(errorsOf(p), "not double-quoted") {
		t.Fatalf("want an unquoted warning, got:\n%s", errorsOf(p))
	}
	p, _ = load(t, ".PHONY: a\n## mcp: x\n## mcp-network: none\na:\n\tdocker run x\n")
	if !strings.Contains(errorsOf(p), "outside the sandbox") {
		t.Fatalf("want a docker warning, got:\n%s", errorsOf(p))
	}
}

func TestLintMakeExpansionInIncludedFile(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	write(t, dir, "Makefile", "include extra.mk\n.PHONY: a\n## mcp: x\n## mcp-arg: N string /[a-z]{1,9}/\na:\n\t@echo \"$$N\"\n")
	write(t, dir, "extra.mk", "OUT := $(shell echo $(N))\n")
	src, _ := Resolve(dir)
	p, err := Load(src)
	if err != nil {
		t.Fatal(err)
	}
	if !p.HasErrors() || !strings.Contains(errorsOf(p), "extra.mk:1:") {
		t.Fatalf("want an error in extra.mk, got:\n%s", errorsOf(p))
	}
}

func TestLintNoFalsePositives(t *testing.T) {
	mk := ".PHONY: a\n" +
		"# A comment may mention $(N) freely.\n" +
		"OTHER := $(shell echo hi)  # and so may a trailing comment: $(N)\n" +
		"## mcp: x -- $(N) in a tag description is a comment too\n" +
		"## mcp-arg: N string /[a-z]{1,9}/ optional\n" +
		"a:\n" +
		"\t@echo \"$$N\" $${N:+--flag \"$$N\"} \"$${N}\" $$(echo ok) $(OTHER) $$$$\n"
	p, _ := load(t, mk)
	if len(p.Problems) != 0 {
		t.Fatalf("unexpected problems:\n%s", errorsOf(p))
	}
}

func TestIncludesArePinned(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	write(t, dir, "Makefile", "include mk/a.mk\n-include missing.mk\n")
	write(t, dir, "mk/a.mk", "include mk/b.mk\n")
	write(t, dir, "mk/b.mk", "X=1\n")
	src, _ := Resolve(dir)
	p, err := Load(src)
	if err != nil || p.HasErrors() {
		t.Fatalf("err=%v problems=%s", err, errorsOf(p))
	}
	var rels []string
	for _, f := range p.Files {
		rels = append(rels, f.Rel)
	}
	if got := strings.Join(rels, ","); got != "Makefile,missing.mk,mk/a.mk,mk/b.mk" {
		t.Fatalf("files = %s", got)
	}
}

func TestResolveOrder(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	write(t, dir, "Makefile", "")
	write(t, dir, "GNUmakefile", "")
	src, err := Resolve(dir)
	if err != nil || filepath.Base(src.File) != "GNUmakefile" {
		t.Fatalf("got %+v, %v", src, err)
	}
	write(t, dir, "ci.mk", "")
	src, _ = Resolve(filepath.Join(dir, "ci.mk"))
	if filepath.Base(src.File) != "ci.mk" || src.Dir != dir {
		t.Fatalf("got %+v", src)
	}
	if _, err := Resolve(t.TempDir()); err == nil {
		t.Fatal("empty dir must fail")
	}
}
