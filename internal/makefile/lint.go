package makefile

import (
	"regexp"
	"strings"
)

var dockerRe = regexp.MustCompile(`(^|[\s;&|(` + "`" + `])(docker|podman)(\s|$)`)

// lintTarget checks a target's recipe for shell-level misuse of its declared
// arguments. Make-level expansion is checked file-wide by lintMakeExpansion.
// Both are lints, not proofs.
func (p *Parsed) lintTarget(file string, t *Target) {
	names := map[string]bool{}
	for _, a := range t.Args {
		names[a.Name] = true
	}
	sandboxed := t.ReadOnly || t.Network == "none"
	for _, rl := range t.Recipe {
		if len(names) > 0 {
			for _, name := range unquotedShellRefs(names, rl.Text) {
				p.addf(file, rl.N, Warning, "target %q: $$%s is not double-quoted; write \"$$%s\"", t.Name, name, name)
			}
		}
		if sandboxed && dockerRe.MatchString(rl.Text) {
			p.addf(file, rl.N, Warning, "target %q: docker/podman hands work to a daemon outside the sandbox; mcp-network and mcp-readonly do not restrict the container", t.Name)
		}
	}
}

// lintMakeExpansion reports every place where make itself would expand a
// declared argument: anywhere in the entry Makefile or an included file,
// including $(shell ...), $(eval ...), conditionals, prerequisites and inline
// recipes. Argument values come from the environment, and make imports the
// environment as variables, so such an expansion places the value textually
// into make or shell code.
func (p *Parsed) lintMakeExpansion() {
	names := map[string]bool{}
	for _, t := range p.Targets {
		for _, a := range t.Args {
			names[a.Name] = true
		}
	}
	if len(names) == 0 {
		return
	}
	for _, f := range p.Files {
		if f.Absent {
			continue
		}
		for n, line := range splitLines(string(f.Content)) {
			text := line
			if !strings.HasPrefix(line, "\t") {
				// make does not expand comments, except in recipe lines.
				text = stripComment(line)
			}
			seen := map[string]bool{}
			for _, ref := range makeRefs(text) {
				if names[ref] && !seen[ref] {
					seen[ref] = true
					p.addf(f.Rel, n+1, Error, "$(%s) expands the argument inside make; reference it only as the quoted shell variable \"$$%s\" in a recipe", ref, ref)
				}
			}
		}
	}
}

// stripComment removes a make comment: everything from the first # that is
// not escaped with a backslash.
func stripComment(line string) string {
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '\\':
			i++
		case '#':
			return line[:i]
		}
	}
	return line
}

// makeRefs returns the variable names make expands on a line: $(NAME),
// ${NAME}, substitution references such as $(NAME:a=b), and single-character
// references such as $N. `$$` is a literal dollar for the shell and is skipped.
// Scanning continues inside $(...) so nested references are found.
func makeRefs(line string) []string {
	var out []string
	for i := 0; i+1 < len(line); i++ {
		if line[i] != '$' {
			continue
		}
		next := line[i+1]
		switch {
		case next == '$':
			i++
		case next == '(' || next == '{':
			j := i + 2
			for j < len(line) && isNameChar(line[j]) {
				j++
			}
			if j > i+2 && j < len(line) && (line[j] == ')' || line[j] == '}' || line[j] == ':') {
				out = append(out, line[i+2:j])
			}
			i++
		case isNameChar(next):
			out = append(out, string(next))
			i++
		}
	}
	return out
}

func isNameChar(c byte) bool {
	return c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
}

// unquotedShellRefs returns declared arguments referenced through the shell
// ($$NAME or $${NAME}) outside double quotes. A braced reference with an
// operator, such as $${NAME:+--flag "$$NAME"}, is accepted: its value is
// quoted inside the operator's word.
func unquotedShellRefs(names map[string]bool, line string) []string {
	var out []string
	var inSingle, inDouble bool
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c == '\\' && !inSingle:
			i++
		case c == '\'' && !inDouble:
			inSingle = !inSingle
		case c == '"' && !inSingle:
			inDouble = !inDouble
		case c == '$' && i+1 < len(line) && line[i+1] == '$':
			name, braced, op, n := shellRef(line[i+2:])
			i += 1 + n
			if names[name] && !inSingle && !inDouble && (!braced || !op) {
				out = append(out, name)
			}
		case c == '$' && i+1 < len(line):
			i++ // a make reference; lintMakeExpansion reports those
		}
	}
	return out
}

// shellRef parses the text after `$$`: NAME, {NAME} or {NAME<op>...}. It
// returns the name, whether it was braced, whether a parameter-expansion
// operator followed the name, and the number of bytes consumed.
func shellRef(s string) (name string, braced, op bool, n int) {
	i := 0
	if strings.HasPrefix(s, "{") {
		braced = true
		i = 1
	}
	start := i
	for i < len(s) && (s[i] == '_' || s[i] >= 'A' && s[i] <= 'Z' || s[i] >= 'a' && s[i] <= 'z' || s[i] >= '0' && s[i] <= '9' && i > start) {
		i++
	}
	name = s[start:i]
	if braced && i < len(s) && s[i] != '}' {
		op = true
	}
	return name, braced, op, i
}
