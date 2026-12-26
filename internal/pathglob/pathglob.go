// Package pathglob is june's one path glob: slash-separated segments, "*" within a segment, "**" across segments.
package pathglob

import (
	"path"
	"path/filepath"
	"strings"
)

// Parse splits a glob into slash-separated segments. A leading "./" and a trailing "/" mean nothing.
// A glob that is empty, absolute, has an empty segment or has a malformed segment pattern is not valid.
func Parse(g string) ([]string, bool) {
	g = strings.TrimSuffix(strings.TrimPrefix(filepath.ToSlash(g), "./"), "/")
	if g == "" || strings.HasPrefix(g, "/") {
		return nil, false
	}
	segs := strings.Split(g, "/")
	for _, s := range segs {
		if s == "" {
			return nil, false
		}
		if _, err := path.Match(s, ""); err != nil {
			return nil, false
		}
	}
	return segs, true
}

// Match matches a parsed glob against path segments: "**" is any number of whole segments, other segments follow path.Match.
func Match(glob, segs []string) bool {
	for len(glob) > 0 {
		if glob[0] == "**" {
			for len(glob) > 1 && glob[1] == "**" {
				glob = glob[1:]
			}
			if len(glob) == 1 {
				return true
			}
			for i := 0; i <= len(segs); i++ {
				if Match(glob[1:], segs[i:]) {
					return true
				}
			}
			return false
		}
		if len(segs) == 0 {
			return false
		}
		if ok, _ := path.Match(glob[0], segs[0]); !ok {
			return false
		}
		glob, segs = glob[1:], segs[1:]
	}
	return len(segs) == 0
}

// MatchesAnyPrefix reports whether any of the parsed globs matches a non-empty leading run of segs,
// that is the path itself or a directory above it.
func MatchesAnyPrefix(globs [][]string, segs []string) bool {
	for n := 1; n <= len(segs); n++ {
		for _, g := range globs {
			if Match(g, segs[:n]) {
				return true
			}
		}
	}
	return false
}
