// Package pin makes sure the Makefile that runs is the one a human approved.
package pin

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/runepost/makemcp/internal/makefile"
)

// Mode selects how the approved Makefile is sourced.
type Mode string

// Pin modes.
const (
	Hash      Mode = "hash"
	Committed Mode = "committed"
	Working   Mode = "working"
)

// ParseMode validates a --pin value.
func ParseMode(s string) (Mode, error) {
	switch m := Mode(s); m {
	case Hash, Committed, Working:
		return m, nil
	}
	return "", fmt.Errorf("invalid --pin %q (use hash, committed or working)", s)
}

const absent = "-"

// Record is one approval.
type Record struct {
	Hash       string            `json:"hash"`
	Files      map[string]string `json:"files"`
	Tools      []string          `json:"tools"`
	ApprovedAt time.Time         `json:"approved_at"`
}

// NewRecord builds the approval for the given files and tool names.
func NewRecord(files []makefile.FileState, tools []string) Record {
	return Record{
		Hash:       Digest(files),
		Files:      fileMap(files),
		Tools:      tools,
		ApprovedAt: time.Now().UTC(),
	}
}

func fileMap(files []makefile.FileState) map[string]string {
	m := make(map[string]string, len(files))
	for _, f := range files {
		if f.Absent {
			m[f.Rel] = absent
		} else {
			m[f.Rel] = f.Hash
		}
	}
	return m
}

// Digest is a single SHA-256 over the pinned set.
func Digest(files []makefile.FileState) string {
	m := fileMap(files)
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		fmt.Fprintf(h, "%s\x00%s\n", k, m[k])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Changed lists the files whose state differs between two snapshots.
func Changed(old, cur []makefile.FileState) []string {
	return diffMaps(fileMap(old), fileMap(cur))
}

func diffMaps(old, cur map[string]string) []string {
	var out []string
	for k, v := range cur {
		if ov, ok := old[k]; !ok || ov != v {
			out = append(out, k)
		}
	}
	for k := range old {
		if _, ok := cur[k]; !ok {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// VerifyApproved checks the files against an approval record.
func VerifyApproved(rec Record, files []makefile.FileState) error {
	if d := diffMaps(rec.Files, fileMap(files)); len(d) > 0 {
		return fmt.Errorf("pin mismatch: %s differs from the approved version (run makemcp approve)", strings.Join(d, ", "))
	}
	return nil
}

// VerifyCommitted checks that every file is identical to Git HEAD.
func VerifyCommitted(dir string, files []makefile.FileState) error {
	for _, f := range files {
		if f.Absent {
			continue
		}
		cmd := exec.Command("git", "show", "HEAD:./"+f.Rel)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
		out, err := cmd.Output()
		if err != nil {
			return fmt.Errorf("pin mismatch: %s is not committed in git HEAD", f.Rel)
		}
		if !bytes.Equal(out, f.Content) {
			return fmt.Errorf("pin mismatch: %s has local changes compared with git HEAD", f.Rel)
		}
	}
	return nil
}

// Store keeps approvals outside the project directory.
type Store struct{ Path string }

// DefaultStore places approvals under $XDG_STATE_HOME/makemcp.
func DefaultStore() (Store, error) {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return Store{}, err
		}
		base = filepath.Join(home, ".local", "state")
	}
	return Store{Path: filepath.Join(base, "makemcp", "approvals.json")}, nil
}

type storeFile struct {
	Version   int               `json:"version"`
	Approvals map[string]Record `json:"approvals"`
}

func (s Store) read() (storeFile, error) {
	sf := storeFile{Version: 1, Approvals: map[string]Record{}}
	data, err := os.ReadFile(s.Path)
	if os.IsNotExist(err) {
		return sf, nil
	}
	if err != nil {
		return sf, err
	}
	if err := json.Unmarshal(data, &sf); err != nil {
		return sf, fmt.Errorf("read %s: %w", s.Path, err)
	}
	if sf.Approvals == nil {
		sf.Approvals = map[string]Record{}
	}
	return sf, nil
}

// Get returns the approval recorded for an entry file.
func (s Store) Get(entry string) (Record, bool, error) {
	sf, err := s.read()
	if err != nil {
		return Record{}, false, err
	}
	r, ok := sf.Approvals[entry]
	return r, ok, nil
}

// Put records an approval, replacing the previous one for the same entry.
func (s Store) Put(entry string, r Record) error {
	sf, err := s.read()
	if err != nil {
		return err
	}
	sf.Approvals[entry] = r
	data, err := json.MarshalIndent(sf, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.Path), ".approvals-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.Path)
}
