package pathglob_test

import (
	"strings"
	"testing"

	"github.com/vicolby/june/internal/pathglob"
)

func TestMatch(t *testing.T) {
	for _, c := range []struct {
		glob, path string
		want       bool
	}{
		{"vendor", "vendor", true},
		{"vendor", "vendor/x.py", false},
		{"*.py", "a.py", true},
		{"*.py", "a/b.py", false},
		{"**/*_pb2.py", "a/b/x_pb2.py", true},
		{"**/*_pb2.py", "x_pb2.py", true},
		{"app/**", "app", true},
		{"app/**", "app/a/b", true},
		{"app/*/x", "app/a/x", true},
		{"app/*/x", "app/a/b/x", false},
	} {
		g, ok := pathglob.Parse(c.glob)
		if !ok {
			t.Fatalf("Parse(%q) rejected", c.glob)
		}
		if got := pathglob.Match(g, strings.Split(c.path, "/")); got != c.want {
			t.Errorf("Match(%q, %q) = %v, want %v", c.glob, c.path, got, c.want)
		}
	}
}

func TestParseRefusesBadGlobs(t *testing.T) {
	for _, g := range []string{"", "/abs", "a//b", "[", "a/["} {
		if _, ok := pathglob.Parse(g); ok {
			t.Errorf("Parse(%q) accepted", g)
		}
	}
	if segs, ok := pathglob.Parse("./vendor/"); !ok || len(segs) != 1 || segs[0] != "vendor" {
		t.Errorf("Parse(./vendor/) = %v, %v", segs, ok)
	}
}
