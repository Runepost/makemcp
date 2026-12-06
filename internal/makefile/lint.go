package makefile

import (
	"regexp"
	"strings"
)

var dockerRe = regexp.MustCompile(`(^|[\s;&|(` + "`" + `])(docker|podman)(\s|$)`)

// lintTarget checks a target's recipe for unsafe use of declared arguments.
// It is a lint, not a proof.
func (p *Parsed) lintTarget(file string, t *Target) {
	names := map[string]bool{}
	for _, a := range t.Args {
		names[a.Name] = true
	}
	sandboxed := t.ReadOnly || t.Network == "none"
	for _, rl := range t.Recipe {
		if len(names) > 0 {
			for _, is := range lintRecipeLine(names, rl.Text) {
				p.addf(file, rl.N, is.level, "target %q: %s", t.Name, is.msg)
			}
		}
		if sandboxed && dockerRe.MatchString(rl.Text) {
			p.addf(file, rl.N, Warning, "target %q: docker/podman hands work to a daemon outside the sandbox; mcp-network and mcp-readonly do not restrict the container", t.Name)
		}
	}
}

type issue struct {
	level Level
	msg   string
}

// lintRecipeLine finds references to declared arguments that bypass the
// "quoted shell variable" delivery model.
func lintRecipeLine(names map[string]bool, line string) []issue {
	var out []issue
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
		case c == '$' && i+1 < len(line):
			next := line[i+1]
			if next == '$' {
				name, braced, op, n := shellRef(line[i+2:])
				i += 1 + n
				if names[name] && !inSingle && (!braced || !op) && !inDouble {
					out = append(out, issue{Warning, "$$" + name + " is not double-quoted; write \"$$" + name + "\""})
				}
				continue
			}
			if next == '(' || next == '{' {
				closer := byte(')')
				if next == '{' {
					closer = '}'
				}
				end := strings.IndexByte(line[i+2:], closer)
				if end >= 0 {
					if n := line[i+2 : i+2+end]; names[strings.TrimSpace(n)] {
						out = append(out, issue{Error, "$(" + strings.TrimSpace(n) + ") expands the argument inside make; reference it as the shell variable \"$$" + strings.TrimSpace(n) + "\""})
					}
				}
				i++
				continue
			}
			if names[string(next)] {
				out = append(out, issue{Error, "$" + string(next) + " expands the argument inside make; reference it as the shell variable \"$$" + string(next) + "\""})
			}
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
