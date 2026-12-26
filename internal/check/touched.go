package check

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

type span struct{ from, to int }

// touchedSet is the lines a change added or edited, by slash-separated path relative to the working directory.
type touchedSet map[string][]span

func (t touchedSet) has(file string, line int) bool {
	for _, s := range t[file] {
		if s.from <= line && line <= s.to {
			return true
		}
	}
	return false
}

// firstIn is the first touched line of file within from..to, if any.
func (t touchedSet) firstIn(file string, from, to int) (int, bool) {
	best := 0
	for _, s := range t[file] {
		lo, hi := max(s.from, from), min(s.to, to)
		if lo <= hi && (best == 0 || lo < best) {
			best = lo
		}
	}
	return best, best != 0
}

// pythonFiles includes excluded paths retained for summary counts, sorted.
func (t touchedSet) pythonFiles() []string {
	var files []string
	for f := range t {
		if path.Ext(f) == ".py" {
			files = append(files, f)
		}
	}
	sort.Strings(files)
	return files
}

// lineCount is the number of distinct touched lines in file, however the spans overlap.
func (t touchedSet) lineCount(file string) int {
	spans := append([]span(nil), t[file]...)
	sort.Slice(spans, func(i, j int) bool { return spans[i].from < spans[j].from })
	n, next := 0, 0
	for _, s := range spans {
		from := max(s.from, next)
		if s.to >= from {
			n += s.to - from + 1
			next = s.to + 1
		}
	}
	return n
}

const listFix = "write one path:7 or path:7-12 per line, with paths relative to the repository root"

// readTouched parses the supplied list, whose paths are relative to the project root.
// Lines outside the working directory are left out, as a git change outside it is, but every Python path must still name a file unless excluded or left out by narrowing.
// The returned message is a complete "<cause>. Fix: <instruction>" refusal.
func readTouched(proj project, r io.Reader, skip *excluder) (touchedSet, pathChanges, *string) {
	fail := func(format string, a ...any) (touchedSet, pathChanges, *string) {
		msg := fmt.Sprintf(format, a...)
		return nil, pathChanges{}, &msg
	}
	set := touchedSet{}
	var paths pathChanges
	var named []string
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		if file, status, ok := parseStatusEntry(line); ok {
			if status == "added" {
				paths.added = append(paths.added, file)
			} else {
				paths.deleted = append(paths.deleted, file)
			}
			continue
		}
		file, sp, err := parseEntry(line)
		if err != nil {
			return fail("changed-lines line %d is not valid: %v. Fix: %s", n, err, listFix)
		}
		if path.Ext(file) == ".py" {
			named = append(named, file)
		}
		if rel, ok := strings.CutPrefix(file, proj.prefix); ok {
			set[rel] = append(set[rel], sp)
		}
	}
	if err := sc.Err(); err != nil {
		return fail("the changed-lines list cannot be read. Fix: %s", listFix)
	}
	slices.Sort(named)
	for _, f := range slices.Compact(named) {
		if skip.excluded(skip.fromRoot(f)) {
			continue
		}
		if !fileExists(proj.dir, f) {
			return fail("changed-lines names %s, which is not a file in the tree. Fix: regenerate the list from the current tree", f)
		}
	}
	return set, paths, nil
}

// parseStatusEntry reads "path:added" or "path:deleted", which tell structure rules that a path came or went.
// Such a line has no line number, so parseEntry would refuse it.
func parseStatusEntry(line string) (file, status string, ok bool) {
	i := strings.LastIndex(line, ":")
	if i <= 0 {
		return "", "", false
	}
	status = line[i+1:]
	if status != "added" && status != "deleted" {
		return "", "", false
	}
	clean, err := cleanEntryPath(line[:i])
	if err != nil {
		return "", "", false
	}
	return clean, status, true
}

func parseEntry(line string) (string, span, error) {
	i := strings.LastIndex(line, ":")
	if i <= 0 || i == len(line)-1 {
		return "", span{}, fmt.Errorf("expected path:N or path:N-M")
	}
	file, lines := line[:i], line[i+1:]

	from, to, isRange := strings.Cut(lines, "-")
	a, err := strconv.Atoi(from)
	if err != nil || a < 1 {
		return "", span{}, fmt.Errorf("expected a line number from 1")
	}
	b := a
	if isRange {
		if b, err = strconv.Atoi(to); err != nil || b < a {
			return "", span{}, fmt.Errorf("expected a line number from %d", a)
		}
	}

	clean, err := cleanEntryPath(file)
	if err != nil {
		return "", span{}, err
	}
	return clean, span{a, b}, nil
}

func cleanEntryPath(file string) (string, error) {
	clean := path.Clean(filepath.ToSlash(file))
	if path.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("the path is not inside the repository")
	}
	return clean, nil
}

func fileExists(dir, rel string) bool {
	info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel)))
	return err == nil && info.Mode().IsRegular()
}
