package pin

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/runepost/makemcp/internal/makefile"
)

func files(kv ...string) []makefile.FileState {
	var fs []makefile.FileState
	for i := 0; i < len(kv); i += 2 {
		if kv[i+1] == "" {
			fs = append(fs, makefile.FileState{Rel: kv[i], Absent: true})
			continue
		}
		fs = append(fs, makefile.FileState{Rel: kv[i], Content: []byte(kv[i+1]), Hash: makefile.HashBytes([]byte(kv[i+1]))})
	}
	return fs
}

func TestDigestAndChanged(t *testing.T) {
	a := files("Makefile", "x", "inc.mk", "y")
	b := files("inc.mk", "y", "Makefile", "x")
	if Digest(a) != Digest(b) {
		t.Error("digest must not depend on order")
	}
	c := files("Makefile", "x", "inc.mk", "changed", "new.mk", "z")
	if got := strings.Join(Changed(a, c), ","); got != "inc.mk,new.mk" {
		t.Errorf("changed = %s", got)
	}
	if Digest(a) == Digest(c) {
		t.Error("digest must change")
	}
	if len(Changed(files("m", ""), files("m", "now exists"))) != 1 {
		t.Error("a previously absent include appearing must count as a change")
	}
}

func TestStoreRoundTrip(t *testing.T) {
	s := Store{Path: filepath.Join(t.TempDir(), "state", "approvals.json")}
	if _, ok, err := s.Get("/p/Makefile"); ok || err != nil {
		t.Fatalf("empty store: %v %v", ok, err)
	}
	rec := NewRecord(files("Makefile", "x"), []string{"test"})
	if err := s.Put("/p/Makefile", rec); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.Get("/p/Makefile")
	if err != nil || !ok || got.Hash != rec.Hash {
		t.Fatalf("%v %v %+v", ok, err, got)
	}
	if err := VerifyApproved(got, files("Makefile", "x")); err != nil {
		t.Error(err)
	}
	if err := VerifyApproved(got, files("Makefile", "evil")); err == nil || !strings.Contains(err.Error(), "Makefile") {
		t.Errorf("want mismatch naming the file, got %v", err)
	}
	if fi, _ := os.Stat(s.Path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", fi.Mode().Perm())
	}
}

func TestVerifyCommitted(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	os.WriteFile(filepath.Join(dir, "Makefile"), []byte("a\n"), 0o644)
	git("add", "Makefile")
	git("commit", "-q", "-m", "init")

	if err := VerifyCommitted(dir, files("Makefile", "a\n")); err != nil {
		t.Fatal(err)
	}
	if err := VerifyCommitted(dir, files("Makefile", "b\n")); err == nil || !strings.Contains(err.Error(), "local changes") {
		t.Errorf("modified: %v", err)
	}
	if err := VerifyCommitted(dir, files("Makefile", "a\n", "new.mk", "x")); err == nil || !strings.Contains(err.Error(), "not committed") {
		t.Errorf("untracked: %v", err)
	}
}
