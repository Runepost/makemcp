package makefile

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Timeout bounds, in seconds.
const (
	DefaultTimeout = 300
	MaxTimeout     = 3600
)

// RecipeLine is one line of a target's recipe, continuations joined.
type RecipeLine struct {
	N    int
	Text string
}

// Target is a tagged, exposable Makefile target.
type Target struct {
	Name        string
	Description string
	Args        []*Arg
	Danger      bool
	Timeout     time.Duration
	ReadOnly    bool
	Network     string // "", "none" or "host"
	Line        int
	Recipe      []RecipeLine
}

var (
	tagRe        = regexp.MustCompile(`^##\s*(mcp(?:-[A-Za-z0-9_]+)?)\s*:\s*(.*?)\s*$`)
	targetNameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
	phonyRe      = regexp.MustCompile(`^\.PHONY\s*:(.*)$`)
	targetVarRe  = regexp.MustCompile(`^\s*[A-Za-z_][A-Za-z0-9_.]*\s*[:+?!]?=`)
)

type tagLine struct {
	line     int
	tag, val string
}

// parseTags reads tag blocks and their targets from the entry file.
func (p *Parsed) parseTags(content, file string) {
	lines := splitLines(content)
	phony := collectPhony(lines)
	seen := map[string]bool{}

	var block []tagLine
	var blockNested bool
	define, cond := 0, 0

	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if m := tagRe.FindStringSubmatch(line); m != nil {
			if len(block) == 0 {
				blockNested = define > 0 || cond > 0
			}
			block = append(block, tagLine{line: i + 1, tag: m[1], val: m[2]})
			continue
		}
		if len(block) > 0 {
			t := p.buildTarget(file, block, line, i+1, phony, blockNested)
			if t != nil {
				if seen[t.Name] {
					p.addf(file, i+1, Error, "target %q is declared twice", t.Name)
				} else {
					seen[t.Name] = true
					t.Recipe = collectRecipe(lines, i+1)
					if inline, ok := inlineRecipe(line); ok {
						t.Recipe = append([]RecipeLine{{N: i + 1, Text: inline}}, t.Recipe...)
					}
					p.lintTarget(file, t)
					p.Targets = append(p.Targets, t)
				}
			}
			block = nil
		}
		if strings.HasPrefix(line, "\t") {
			continue
		}
		switch w := firstWord(line); w {
		case "define":
			define++
		case "endef":
			if define > 0 {
				define--
			}
		case "ifeq", "ifneq", "ifdef", "ifndef":
			cond++
		case "endif":
			if cond > 0 {
				cond--
			}
		}
	}
	if len(block) > 0 {
		p.addf(file, block[0].line, Error, "tags are not followed by a target line")
	}
}

func firstWord(line string) string {
	f := strings.Fields(line)
	if len(f) == 0 {
		return ""
	}
	return f[0]
}

// collectPhony gathers the names listed on .PHONY lines.
func collectPhony(lines []string) map[string]bool {
	phony := map[string]bool{}
	for i := 0; i < len(lines); i++ {
		m := phonyRe.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		text := m[1]
		for strings.HasSuffix(strings.TrimRight(text, " \t"), `\`) && i+1 < len(lines) {
			text = strings.TrimSuffix(strings.TrimRight(text, " \t"), `\`) + " " + lines[i+1]
			i++
		}
		if j := strings.Index(text, "#"); j >= 0 {
			text = text[:j]
		}
		for _, n := range strings.Fields(text) {
			phony[n] = true
		}
	}
	return phony
}

// inlineRecipe returns the recipe written on the target line itself, as in
// `name: prereqs ; command`.
func inlineRecipe(line string) (string, bool) {
	_, rest, ok := strings.Cut(line, ":")
	if !ok {
		return "", false
	}
	_, recipe, ok := strings.Cut(rest, ";")
	if !ok {
		return "", false
	}
	return strings.TrimSpace(recipe), true
}

// collectRecipe returns the recipe lines that follow the target line at
// lines[from-1].
func collectRecipe(lines []string, from int) []RecipeLine {
	var out []RecipeLine
	for j := from; j < len(lines); j++ {
		l := lines[j]
		switch {
		case strings.HasPrefix(l, "\t"):
			n := j + 1
			text := strings.TrimPrefix(l, "\t")
			for strings.HasSuffix(text, `\`) && j+1 < len(lines) {
				j++
				text = strings.TrimSuffix(text, `\`) + " " + strings.TrimSpace(lines[j])
			}
			out = append(out, RecipeLine{N: n, Text: text})
		case strings.TrimSpace(l) == "", strings.HasPrefix(strings.TrimSpace(l), "#"):
			continue
		default:
			return out
		}
	}
	return out
}

// buildTarget validates one tag block against its target line.
func (p *Parsed) buildTarget(file string, block []tagLine, line string, lineNo int, phony map[string]bool, nested bool) *Target {
	first := block[0].line
	name, why := parseTargetLine(line)
	if why != "" {
		p.addf(file, first, Error, "%s; the target cannot be exposed", why)
		return nil
	}
	if nested {
		p.addf(file, first, Error, "target %q is inside a define or conditional block and cannot be exposed", name)
		return nil
	}

	t := &Target{Name: name, Line: lineNo, Timeout: DefaultTimeout * time.Second}
	ok := true
	fail := func(l int, format string, v ...any) {
		p.addf(file, l, Error, "target %q: "+format, append([]any{name}, v...)...)
		ok = false
	}
	have := map[string]bool{}
	argNames := map[string]bool{}

	for _, b := range block {
		single := b.tag != "mcp-arg"
		if single && have[b.tag] {
			fail(b.line, "duplicate %s tag", b.tag)
			continue
		}
		have[b.tag] = true
		switch b.tag {
		case "mcp":
			if b.val == "" {
				fail(b.line, "mcp needs a description")
			}
			t.Description = b.val
		case "mcp-arg":
			a, err := parseArgSpec(b.val)
			if err != nil {
				fail(b.line, "%v", err)
				continue
			}
			if argNames[a.Name] {
				fail(b.line, "argument %s is declared twice", a.Name)
				continue
			}
			argNames[a.Name] = true
			if err := a.CheckDefault(p.Dir); err != nil {
				fail(b.line, "invalid default: %v", err)
				continue
			}
			t.Args = append(t.Args, a)
		case "mcp-danger":
			v, err := parseBool(b.val)
			if err != nil {
				fail(b.line, "mcp-danger: %v", err)
			}
			t.Danger = v
		case "mcp-readonly":
			v, err := parseBool(b.val)
			if err != nil {
				fail(b.line, "mcp-readonly: %v", err)
			}
			t.ReadOnly = v
		case "mcp-timeout":
			n, err := strconv.Atoi(b.val)
			if err != nil || n < 1 || n > MaxTimeout {
				fail(b.line, "mcp-timeout must be a number of seconds from 1 to %d", MaxTimeout)
				continue
			}
			t.Timeout = time.Duration(n) * time.Second
		case "mcp-network":
			switch b.val {
			case "none", "host":
				t.Network = b.val
			default:
				fail(b.line, "mcp-network must be none or host (destination allowlists are not supported)")
			}
		case "mcp-args":
			fail(b.line, "mcp-args was removed; declare one mcp-arg line per argument")
		default:
			fail(b.line, "unknown tag %s", b.tag)
		}
	}
	if !have["mcp"] {
		fail(first, "tags without an `## mcp:` line; the target is not exposed")
	}
	if !phony[name] {
		fail(first, "not listed in .PHONY; a file or directory of the same name would make make skip it")
	}
	if !ok {
		return nil
	}
	return t
}

func parseBool(v string) (bool, error) {
	switch v {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, fmt.Errorf("expected true or false, got %q", v)
}

// parseTargetLine returns the target name, or a reason it cannot be exposed.
func parseTargetLine(line string) (name, why string) {
	switch trimmed := strings.TrimSpace(line); {
	case strings.HasPrefix(line, "\t"):
		return "", "tags must be directly above the target line, not above a recipe line"
	case trimmed == "":
		return "", "a blank line follows the tags instead of a target"
	case strings.HasPrefix(trimmed, "#"):
		return "", "a comment follows the tags instead of a target"
	}
	i := strings.Index(line, ":")
	if i < 0 {
		return "", "the line below the tags is not a target"
	}
	lhs, rest := line[:i], line[i+1:]
	if strings.Contains(lhs, "=") || strings.HasPrefix(rest, "=") || strings.HasPrefix(rest, ":=") || strings.HasPrefix(rest, "::=") {
		return "", "the line below the tags is a variable assignment"
	}
	if strings.HasPrefix(rest, ":") {
		return "", "double-colon rules are not supported"
	}
	if targetVarRe.MatchString(rest) {
		return "", "target-specific variable lines are not supported"
	}
	fields := strings.Fields(lhs)
	switch {
	case len(fields) == 0:
		return "", "the target line has no name"
	case len(fields) > 1:
		return "", "multi-target lines are not supported"
	case strings.Contains(fields[0], "%"):
		return "", "pattern rules are not supported"
	case strings.Contains(fields[0], "$"):
		return "", "computed target names are not supported"
	case !targetNameRe.MatchString(fields[0]):
		return "", fmt.Sprintf("target name %q must match [a-z][a-z0-9_-]*", fields[0])
	}
	return fields[0], ""
}

// ArgNames returns the declared argument names, sorted.
func (t *Target) ArgNames() []string {
	n := make([]string, 0, len(t.Args))
	for _, a := range t.Args {
		n = append(n, a.Name)
	}
	sort.Strings(n)
	return n
}

// Value is one validated argument ready for the environment.
type Value struct{ Name, Value string }

// Prepare validates a call's arguments and fills defaults. Unknown arguments,
// missing required ones and constraint violations are errors.
func (t *Target) Prepare(args map[string]any, projectDir string) ([]Value, error) {
	known := map[string]bool{}
	for _, a := range t.Args {
		known[a.Name] = true
	}
	var unknown []string
	for k := range args {
		if !known[k] {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return nil, fmt.Errorf("unknown argument %q", unknown[0])
	}

	var out []Value
	for _, a := range t.Args {
		v, ok := args[a.Name]
		if v == nil {
			ok = false
		}
		if !ok {
			switch {
			case a.Default != nil:
				dv, err := a.defaultValue()
				if err != nil {
					return nil, err
				}
				v = dv
			case a.Optional:
				continue
			default:
				return nil, fmt.Errorf("missing required argument %s", a.Name)
			}
		}
		s, err := a.Validate(v, projectDir)
		if err != nil {
			return nil, err
		}
		out = append(out, Value{Name: a.Name, Value: s})
	}
	return out, nil
}

// InputSchema returns the tool's JSON Schema.
func (t *Target) InputSchema() map[string]any {
	props := map[string]any{}
	required := []string{}
	for _, a := range t.Args {
		props[a.Name] = a.Schema()
		if a.Required() {
			required = append(required, a.Name)
		}
	}
	return map[string]any{
		"type":                 "object",
		"properties":           props,
		"required":             required,
		"additionalProperties": false,
	}
}
