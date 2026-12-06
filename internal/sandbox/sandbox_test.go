package sandbox

import (
	"strings"
	"testing"
)

func TestNoneBackend(t *testing.T) {
	b, err := Select("none")
	if err != nil {
		t.Fatal(err)
	}
	if !b.Supports(false, false) || b.Supports(true, false) || b.Supports(false, true) {
		t.Error("none must only support runs without limits")
	}
	if got := b.Wrap([]string{"make"}, "/p", false, false); len(got) != 1 {
		t.Errorf("wrap = %v", got)
	}
}

func TestBwrapWrap(t *testing.T) {
	b := bwrap{path: "/usr/bin/bwrap"}
	got := strings.Join(b.Wrap([]string{"make", "t"}, "/p", true, true), " ")
	for _, want := range []string{"--ro-bind /p /p", "--unshare-net", "-- make t"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q missing %q", got, want)
		}
	}
	got = strings.Join(b.Wrap([]string{"make"}, "/p", false, false), " ")
	if strings.Contains(got, "--unshare-net") || strings.Contains(got, "--ro-bind") {
		t.Errorf("unexpected limits in %q", got)
	}
}

func TestSelectInvalid(t *testing.T) {
	if _, err := Select("docker"); err == nil {
		t.Error("want error")
	}
}
