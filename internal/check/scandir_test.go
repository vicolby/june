package check_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vicolby/june/internal/check"
)

// failAtSnapshot puts a git first on PATH that behaves as the real one except for ls-tree, the command
// that reads the structure snapshot, which runs only after the post-image of a staged change is on disk.
// Before ls-tree runs it records the scratch directory's entries, to prove the post-image was there, and runs
// then: ls-tree prints failure (a refusal) or, when signal is set, touches signal and blocks until killed.
// It returns the file that holds the recorded entries.
func failAtSnapshot(t *testing.T, scratch, signal string) string {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	astGrep, err := exec.LookPath("ast-grep")
	if err != nil {
		t.Fatal(err)
	}
	seen := filepath.Join(t.TempDir(), "seen")
	then := `echo "git: injected ls-tree failure" >&2; exit 128`
	if signal != "" {
		then = `: > '` + signal + `'; exec /bin/sleep 60`
	}
	script := "#!/bin/sh\n" +
		`if [ "$1" = ls-tree ]; then /bin/ls '` + scratch + `' > '` + seen + `'; ` + then + "; fi\n" +
		`exec '` + real + `' "$@"` + "\n"
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	// The fake git first, then the directory of the tools june runs: the process PATH is not read here.
	t.Setenv("PATH", strings.Join([]string{bin, filepath.Dir(astGrep), filepath.Dir(real)}, string(os.PathListSeparator)))
	return seen
}

// scratchRun is a run with a changed Python file and structure rules, so june reads the snapshot last.
// A staged run stages the post-image in a june-post-* directory; a local run with an untracked file
// builds a private index in a june-git-* one. It points TMPDIR at an empty directory it returns, where
// every scratch directory lands.
type scratchRun struct {
	name   string
	prefix string // what the scratch directory is called
	env    func(t *testing.T) (check.Env, check.Request)
}

var scratchRuns = []scratchRun{
	{"staged", "june-post-", func(t *testing.T) (check.Env, check.Request) {
		env := repo(t, layoutRules)
		write(t, filepath.Join(env.Dir, "new.py"), old)
		git(t, env.Dir, "add", "new.py")
		return hook(env, nil), check.Request{}
	}},
	{"local", "june-git-", func(t *testing.T) (check.Env, check.Request) {
		env := repo(t, layoutRules)
		write(t, filepath.Join(env.Dir, "new.py"), old)
		return env, check.Request{Base: "main"}
	}},
}

func (r scratchRun) start(t *testing.T) (check.Env, check.Request, string) {
	t.Helper()
	env, req := r.env(t)
	scratch := t.TempDir()
	t.Setenv("TMPDIR", scratch)
	return env, req, scratch
}

func assertNoScratch(t *testing.T, run scratchRun, scratch, seen string) {
	t.Helper()
	recorded, err := os.ReadFile(seen)
	if err != nil {
		t.Fatalf("git ls-tree never ran: %v", err)
	}
	if !strings.Contains(string(recorded), run.prefix) {
		t.Fatalf("scratch entries before the snapshot = %q, want %s*", recorded, run.prefix)
	}
	entries, err := os.ReadDir(scratch)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		t.Errorf("scratch directory left behind: %s", filepath.Join(scratch, e.Name()))
	}
}

func TestScratchDirectoriesAreRemovedAfterAnEarlyRefusal(t *testing.T) {
	for _, run := range scratchRuns {
		t.Run(run.name, func(t *testing.T) {
			env, req, scratch := run.start(t)
			seen := failAtSnapshot(t, scratch, "")
			res, err := check.Change(context.Background(), env, req)
			if err != nil {
				t.Fatal(err)
			}
			if res.Exit != 2 || !strings.Contains(string(res.Out), "git could not list the paths of the change") {
				t.Fatalf("Exit = %d, Out = %q, want the snapshot refusal", res.Exit, res.Out)
			}
			assertNoScratch(t, run, scratch, seen)
		})
	}
}

func TestScratchDirectoriesAreRemovedAfterCancellation(t *testing.T) {
	for _, run := range scratchRuns {
		t.Run(run.name, func(t *testing.T) {
			env, req, scratch := run.start(t)
			signal := filepath.Join(t.TempDir(), "blocked")
			seen := failAtSnapshot(t, scratch, signal)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := check.Change(ctx, env, req)
				done <- err
			}()
			deadline := time.After(30 * time.Second)
			for {
				if _, err := os.Stat(signal); err == nil {
					break
				}
				select {
				case err := <-done:
					t.Fatalf("Change returned %v before the snapshot blocked", err)
				case <-deadline:
					t.Fatal("the snapshot never started")
				case <-time.After(10 * time.Millisecond):
				}
			}
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("Change error = %v, want context.Canceled", err)
				}
			case <-time.After(30 * time.Second):
				t.Fatal("Change stayed blocked after cancellation")
			}
			assertNoScratch(t, run, scratch, seen)
		})
	}
}
