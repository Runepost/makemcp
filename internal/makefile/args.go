package makefile

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// MaxValueBytes is the largest argument value the gateway accepts.
const MaxValueBytes = 1024

// ArgType is the declared type of a tool argument.
type ArgType string

// Supported argument types.
const (
	TypeInt    ArgType = "int"
	TypeBool   ArgType = "bool"
	TypeEnum   ArgType = "enum"
	TypeString ArgType = "string"
	TypePath   ArgType = "path"
)

var (
	argNameRe        = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	rangeRe          = regexp.MustCompile(`^(-?[0-9]+)\.\.(-?[0-9]+)$`)
	reservedPrefixes = []string{"MAKE", "LD_", "DYLD_", "MAKEMCP_", "LC_"}
	reservedNames    = map[string]bool{
		"PATH": true, "HOME": true, "SHELL": true, "IFS": true, "ENV": true,
		"BASH_ENV": true, "SHELLOPTS": true, "PS4": true, "CDPATH": true,
		"GLOBIGNORE": true, "CURDIR": true, "LANG": true, "TMPDIR": true,
		"USER": true,
		// GNU make reads flags from GNUMAKEFLAGS as it does from MAKEFLAGS, and
		// the gateway scrubs it from the inherited environment for that reason.
		"GNUMAKEFLAGS": true,
	}
)

// IsReserved reports whether name may not be used as an argument name.
func IsReserved(name string) bool {
	if reservedNames[name] {
		return true
	}
	for _, p := range reservedPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// Arg is one declared tool argument.
type Arg struct {
	Name        string
	Type        ArgType
	Min, Max    int64    // int only
	Enum        []string // enum only
	Pattern     string   // string only, as written by the author
	Optional    bool
	Default     *string
	Description string

	re *regexp.Regexp
}

// Required reports whether a call must supply the argument.
func (a *Arg) Required() bool { return !a.Optional && a.Default == nil }

func (a *Arg) errf(format string, v ...any) error {
	return fmt.Errorf("argument %s: %s", a.Name, fmt.Sprintf(format, v...))
}

// parseArgSpec parses the value of an `## mcp-arg:` line.
func parseArgSpec(val string) (*Arg, error) {
	name, rest := cutField(val)
	if name == "" {
		return nil, fmt.Errorf("mcp-arg needs a name and a type")
	}
	if !argNameRe.MatchString(name) {
		return nil, fmt.Errorf("invalid argument name %q: must match [A-Z][A-Z0-9_]*", name)
	}
	if IsReserved(name) {
		return nil, fmt.Errorf("argument name %q is reserved", name)
	}
	typ, rest := cutField(rest)
	a := &Arg{Name: name, Type: ArgType(typ)}

	var tail string
	switch a.Type {
	case TypeInt:
		c, r := cutField(rest)
		m := rangeRe.FindStringSubmatch(c)
		if m == nil {
			return nil, fmt.Errorf("argument %s: int needs a range such as 1..5", name)
		}
		a.Min, _ = strconv.ParseInt(m[1], 10, 64)
		a.Max, _ = strconv.ParseInt(m[2], 10, 64)
		if a.Min > a.Max {
			return nil, fmt.Errorf("argument %s: empty range %s", name, c)
		}
		tail = r
	case TypeEnum:
		c, r := cutField(rest)
		if c == "" || strings.HasPrefix(c, "--") || c == "optional" || strings.HasPrefix(c, "default=") {
			return nil, fmt.Errorf("argument %s: enum needs a comma-separated value list", name)
		}
		seen := map[string]bool{}
		for _, v := range strings.Split(c, ",") {
			if v == "" || strings.ContainsAny(v, "$\x00\r\n") {
				return nil, fmt.Errorf("argument %s: invalid enum value %q", name, v)
			}
			if seen[v] {
				return nil, fmt.Errorf("argument %s: duplicate enum value %q", name, v)
			}
			seen[v] = true
			a.Enum = append(a.Enum, v)
		}
		tail = r
	case TypeString:
		rest = strings.TrimSpace(rest)
		if !strings.HasPrefix(rest, "/") {
			return nil, fmt.Errorf("argument %s: string needs a /regex/ pattern", name)
		}
		end := regexEnd(rest)
		if end < 0 {
			return nil, fmt.Errorf("argument %s: unterminated /regex/ (write a literal / as \\/)", name)
		}
		a.Pattern = rest[1:end]
		if a.Pattern == "" {
			return nil, fmt.Errorf("argument %s: empty pattern", name)
		}
		re, err := regexp.Compile(`\A(?:` + a.Pattern + `)\z`)
		if err != nil {
			return nil, fmt.Errorf("argument %s: invalid pattern: %w", name, err)
		}
		a.re = re
		tail = rest[end+1:]
	case TypeBool, TypePath:
		tail = rest
	case "":
		return nil, fmt.Errorf("argument %s: missing type", name)
	default:
		return nil, fmt.Errorf("argument %s: unknown type %q (use int, bool, enum, string or path)", name, typ)
	}

	if err := a.parseTail(tail); err != nil {
		return nil, err
	}
	return a, nil
}

// parseTail parses `[optional | default=<value>] [-- <description>]`.
func (a *Arg) parseTail(tail string) error {
	tail = strings.TrimSpace(tail)
	if tok, r := cutField(tail); tok != "" && !strings.HasPrefix(tok, "--") {
		switch {
		case tok == "optional":
			a.Optional = true
		case strings.HasPrefix(tok, "default="):
			d := strings.TrimPrefix(tok, "default=")
			if d == "" {
				return fmt.Errorf("argument %s: empty default", a.Name)
			}
			a.Default = &d
		default:
			return fmt.Errorf("argument %s: unexpected %q (expected optional, default=<value> or -- <description>)", a.Name, tok)
		}
		tail = strings.TrimSpace(r)
	}
	if tail == "" {
		return nil
	}
	if !strings.HasPrefix(tail, "--") {
		return fmt.Errorf("argument %s: unexpected %q (expected -- <description>)", a.Name, tail)
	}
	a.Description = strings.TrimSpace(strings.TrimPrefix(tail, "--"))
	return nil
}

// cutField splits s at the first run of whitespace.
func cutField(s string) (field, rest string) {
	s = strings.TrimSpace(s)
	i := strings.IndexAny(s, " \t")
	if i < 0 {
		return s, ""
	}
	return s[:i], strings.TrimSpace(s[i:])
}

// regexEnd returns the index of the closing slash of a /regex/ that starts at
// s[0]. A literal slash inside the pattern must be written \/, so the first
// unescaped slash ends the pattern.
func regexEnd(s string) int {
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '/':
			return i
		}
	}
	return -1
}

// CheckDefault validates the declared default against the argument's own
// constraint.
func (a *Arg) CheckDefault(projectDir string) error {
	if a.Default == nil {
		return nil
	}
	v, err := a.defaultValue()
	if err != nil {
		return err
	}
	_, err = a.Validate(v, projectDir)
	return err
}

// defaultValue converts the textual default to the Go type Validate expects.
func (a *Arg) defaultValue() (any, error) {
	d := *a.Default
	switch a.Type {
	case TypeInt:
		n, err := strconv.ParseInt(d, 10, 64)
		if err != nil {
			return nil, a.errf("default %q is not an integer", d)
		}
		return n, nil
	case TypeBool:
		switch d {
		case "true", "1":
			return true, nil
		case "false", "0":
			return false, nil
		}
		return nil, a.errf("default %q is not a boolean (use true or false)", d)
	default:
		return d, nil
	}
}

// Validate checks one call value against the declared type and the rules that
// apply to every value. It returns the string delivered in the environment.
func (a *Arg) Validate(v any, projectDir string) (string, error) {
	switch a.Type {
	case TypeInt:
		n, err := toInt(v)
		if err != nil {
			return "", a.errf("%v", err)
		}
		if n < a.Min || n > a.Max {
			return "", a.errf("%d is outside the range %d..%d", n, a.Min, a.Max)
		}
		return strconv.FormatInt(n, 10), nil

	case TypeBool:
		b, ok := v.(bool)
		if !ok {
			return "", a.errf("must be a boolean")
		}
		if b {
			return "1", nil
		}
		return "", nil
	}

	s, ok := v.(string)
	if !ok {
		return "", a.errf("must be a string")
	}
	if len(s) > MaxValueBytes {
		return "", a.errf("value is longer than %d bytes", MaxValueBytes)
	}

	if a.Type == TypeEnum {
		for _, e := range a.Enum {
			if s == e {
				return s, nil
			}
		}
		return "", a.errf("%q is not one of %s", s, strings.Join(a.Enum, ", "))
	}

	if strings.ContainsAny(s, "\x00\r\n$") {
		return "", a.errf("value contains a forbidden character (NUL, CR, LF or $)")
	}
	if strings.HasPrefix(s, "-") {
		return "", a.errf("value may not start with '-'")
	}

	if a.Type == TypeString {
		if !a.re.MatchString(s) {
			return "", a.errf("value does not match the pattern /%s/", a.Pattern)
		}
		return s, nil
	}
	return validatePath(a, s, projectDir)
}

// validatePath enforces that a path stays inside the project directory.
func validatePath(a *Arg, s, projectDir string) (string, error) {
	if s == "" {
		return "", a.errf("path is empty")
	}
	if filepath.IsAbs(s) || strings.HasPrefix(s, "/") || strings.HasPrefix(s, `\`) {
		return "", a.errf("path must be relative to the project directory")
	}
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return "", a.errf("path may not contain '..'")
		}
	}
	clean := filepath.Clean(s)
	if err := insideAfterSymlinks(projectDir, filepath.Join(projectDir, clean)); err != nil {
		return "", a.errf("%v", err)
	}
	return "./" + filepath.ToSlash(clean), nil
}

// maxSymlinkHops bounds symlink resolution, as the kernel does, so a link
// loop cannot hang validation.
const maxSymlinkHops = 40

// insideAfterSymlinks resolves the longest existing prefix of full and checks
// that the result is still inside dir (which must already be symlink-free).
// A dangling symlink is followed to where it points, so a link to a file that
// does not exist yet cannot be used to create that file outside dir.
func insideAfterSymlinks(dir, full string) error {
	return resolveInside(dir, full, 0)
}

func resolveInside(dir, full string, hops int) error {
	if hops > maxSymlinkHops {
		return fmt.Errorf("cannot resolve path: too many levels of symbolic links")
	}
	p, tail := full, ""
	for {
		r, err := filepath.EvalSymlinks(p)
		if err == nil {
			resolved := filepath.Join(r, tail)
			rel, err := filepath.Rel(dir, resolved)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return fmt.Errorf("path resolves outside the project directory")
			}
			return nil
		}
		if !os.IsNotExist(err) {
			return fmt.Errorf("cannot resolve path: %w", err)
		}
		// p does not resolve. If p itself is a symlink, it dangles: follow it.
		if fi, lerr := os.Lstat(p); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
			target, rerr := os.Readlink(p)
			if rerr != nil {
				return fmt.Errorf("cannot resolve path: %w", rerr)
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(p), target)
			}
			return resolveInside(dir, filepath.Join(target, tail), hops+1)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return fmt.Errorf("path resolves outside the project directory")
		}
		tail = filepath.Join(filepath.Base(p), tail)
		p = parent
	}
}

func toInt(v any) (int64, error) {
	switch n := v.(type) {
	case int:
		return int64(n), nil
	case int64:
		return n, nil
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, fmt.Errorf("must be an integer")
		}
		return i, nil
	case float64:
		if n != math.Trunc(n) || math.Abs(n) > 1<<53 {
			return 0, fmt.Errorf("must be an integer")
		}
		return int64(n), nil
	}
	return 0, fmt.Errorf("must be an integer")
}

// Schema returns the JSON Schema fragment for the argument.
func (a *Arg) Schema() map[string]any {
	m := map[string]any{}
	switch a.Type {
	case TypeInt:
		m["type"] = "integer"
		m["minimum"] = a.Min
		m["maximum"] = a.Max
	case TypeBool:
		m["type"] = "boolean"
	case TypeEnum:
		m["type"] = "string"
		m["enum"] = a.Enum
	case TypeString:
		m["type"] = "string"
		m["pattern"] = "^(?:" + a.Pattern + ")$"
	case TypePath:
		m["type"] = "string"
	}
	if a.Description != "" {
		m["description"] = a.Description
	} else if a.Type == TypePath {
		m["description"] = "Path relative to the project directory"
	}
	if a.Default != nil {
		if v, err := a.defaultValue(); err == nil {
			m["default"] = v
		}
	}
	return m
}
