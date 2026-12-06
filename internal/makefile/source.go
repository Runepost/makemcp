// Package makefile resolves a Makefile, reads its `##` tags as text and turns
// them into validated tool definitions. It never runs make.
package makefile

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var makefileNames = []string{"GNUmakefile", "makefile", "Makefile"}

// Source identifies the one Makefile a gateway serves.
type Source struct {
	Dir  string // absolute, symlink-free project directory
	File string // absolute path of the entry Makefile
}

// Rel returns the entry file's path relative to the project directory.
func (s Source) Rel() string {
	r, err := filepath.Rel(s.Dir, s.File)
	if err != nil {
		return filepath.Base(s.File)
	}
	return filepath.ToSlash(r)
}

// Resolve turns a directory or Makefile path into a Source.
func Resolve(p string) (Source, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return Source{}, err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return Source{}, err
	}
	fi, err := os.Stat(real)
	if err != nil {
		return Source{}, err
	}
	if !fi.IsDir() {
		return Source{Dir: filepath.Dir(real), File: real}, nil
	}
	entries, err := os.ReadDir(real)
	if err != nil {
		return Source{}, err
	}
	have := map[string]bool{} // exact names, so case-insensitive filesystems behave like make
	for _, e := range entries {
		have[e.Name()] = true
	}
	for _, n := range makefileNames {
		if !have[n] {
			continue
		}
		c := filepath.Join(real, n)
		st, err := os.Stat(c)
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		f, err := filepath.EvalSymlinks(c)
		if err != nil {
			return Source{}, err
		}
		return Source{Dir: real, File: f}, nil
	}
	return Source{}, fmt.Errorf("no GNUmakefile, makefile or Makefile in %s", real)
}

// FileState is one file of the pinned set.
type FileState struct {
	Path    string // absolute path
	Rel     string // slash-separated path relative to the project directory
	Hash    string // hex SHA-256 of Content; empty when Absent
	Absent  bool   // an optional (-include) file that does not exist
	Content []byte
}

// HashBytes returns the hex SHA-256 of b.
func HashBytes(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Level is the severity of a Problem.
type Level int

// Problem severities.
const (
	Warning Level = iota
	Error
)

// Problem is a finding reported by Load.
type Problem struct {
	File  string
	Line  int
	Level Level
	Msg   string
}

func (p Problem) String() string {
	lvl := "warning"
	if p.Level == Error {
		lvl = "error"
	}
	if p.Line > 0 {
		return fmt.Sprintf("%s:%d: %s: %s", p.File, p.Line, lvl, p.Msg)
	}
	return fmt.Sprintf("%s: %s: %s", p.File, lvl, p.Msg)
}

// Parsed is the result of reading a Makefile.
type Parsed struct {
	Source
	Files    []FileState // entry file and every included file, sorted by Rel
	Targets  []*Target   // tagged targets in file order
	Problems []Problem
}

// HasErrors reports whether any problem is an error.
func (p *Parsed) HasErrors() bool {
	for _, pr := range p.Problems {
		if pr.Level == Error {
			return true
		}
	}
	return false
}

func (p *Parsed) addf(file string, line int, lvl Level, format string, v ...any) {
	p.Problems = append(p.Problems, Problem{File: file, Line: line, Level: lvl, Msg: fmt.Sprintf(format, v...)})
}

// Load reads the entry file and its includes once, and parses the tags from
// the bytes it read, so the pinned hashes describe exactly what was parsed.
func Load(src Source) (*Parsed, error) {
	data, err := os.ReadFile(src.File)
	if err != nil {
		return nil, err
	}
	p := &Parsed{Source: src}
	entry := FileState{Path: src.File, Rel: src.Rel(), Hash: HashBytes(data), Content: data}
	p.Files = []FileState{entry}
	visited := map[string]bool{src.File: true}
	p.scanIncludes(entry, visited)
	sort.Slice(p.Files, func(i, j int) bool { return p.Files[i].Rel < p.Files[j].Rel })
	p.parseTags(string(data), entry.Rel)
	p.lintMakeExpansion()
	return p, nil
}

var includeRe = regexp.MustCompile(`^\s*(-include|sinclude|include)\s+(.*)$`)

// scanIncludes adds every file named by an include line, recursively.
func (p *Parsed) scanIncludes(f FileState, visited map[string]bool) {
	for n, line := range splitLines(string(f.Content)) {
		if strings.HasPrefix(line, "\t") {
			continue
		}
		if i := strings.Index(line, "#"); i >= 0 {
			line = line[:i]
		}
		m := includeRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		optional := m[1] != "include"
		for _, name := range strings.Fields(m[2]) {
			p.addInclude(f, n+1, name, optional, visited)
		}
	}
}

func (p *Parsed) addInclude(from FileState, line int, name string, optional bool, visited map[string]bool) {
	if strings.ContainsAny(name, "$*?[") {
		p.addf(from.Rel, line, Error, "include %q must be a literal path (no variables or wildcards)", name)
		return
	}
	full := name
	if !filepath.IsAbs(full) {
		full = filepath.Join(p.Dir, name)
	}
	full = filepath.Clean(full)
	if !within(p.Dir, full) {
		p.addf(from.Rel, line, Error, "include %q is outside the project directory", name)
		return
	}
	rel, _ := filepath.Rel(p.Dir, full)
	rel = filepath.ToSlash(rel)

	real, err := filepath.EvalSymlinks(full)
	if err != nil {
		if os.IsNotExist(err) {
			if optional {
				p.Files = append(p.Files, FileState{Path: full, Rel: rel, Absent: true})
				return
			}
			p.addf(from.Rel, line, Error, "included file %q does not exist", name)
			return
		}
		p.addf(from.Rel, line, Error, "cannot resolve include %q: %v", name, err)
		return
	}
	if !within(p.Dir, real) {
		p.addf(from.Rel, line, Error, "include %q resolves outside the project directory", name)
		return
	}
	if visited[real] {
		return
	}
	visited[real] = true
	data, err := os.ReadFile(real)
	if err != nil {
		p.addf(from.Rel, line, Error, "cannot read include %q: %v", name, err)
		return
	}
	fs := FileState{Path: real, Rel: rel, Hash: HashBytes(data), Content: data}
	p.Files = append(p.Files, fs)
	p.scanIncludes(fs, visited)
}

// within reports whether path is dir or lies below it (lexically).
func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func splitLines(s string) []string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	return lines
}
