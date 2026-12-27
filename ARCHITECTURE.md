# Architecture

This document applies VISION.md. Where the two disagree, VISION.md wins.
It holds the module map and the invariants. Everything else is in the code and its tests; the package comments and `june --help` are the reference for signatures, flags and formats.

## Modules

```
cmd/june -> check -> rules      (load and verify rules, scan files, extract import statements)
                           -> structure (judge directory layout over the file tree)
                           -> imports   (resolve import statements and judge the edges)
                  -> structure          (build the tree and change inputs)
                  -> imports            (resolve against the tree and the roots)
                  -> diag               (render diagnostics)
```

Layout: `cmd/june`, `internal/{check,rules,structure,imports,diag,pathglob}`, plus `internal/install`. Tests keep fixture rules in `testdata/rules` and `internal/rules/testdata`; june ships no rules.

- `cmd/june` is a shell and owns no decision. It maps flags to a `check.Request`, snapshots the environment, writes the output and report files, and returns the exit code.
- `check` is the deep module. It decides a change's findings, opt-outs and exit code. It hides repo discovery, CI detection and scope inference, merge-base and shallow-clone handling, diff parsing, the changed-lines list parser, opt-out matching and sorting. `Change` gathers inputs and renders the result; `adjudicate.go` owns the pure verdict rules and summary, while `git.go` owns the HEAD/base probe.
- `rules` owns ast-grep rules, their sidecar examples (`rule-tests/<id>-test.yml`), the shared `utils/` rules and the `june new` scaffold. A rule set loads only if every example behaves, so an unverified rule never produces a verdict. It checks the ast-grep version before verifying examples, stages files at their repository-root paths so a rule's `files` and `ignores` apply the same from any directory, refuses rule keys june does not use (`note` and `url` are used: they travel with each finding), runs ast-grep and hides the invocation, source encodings, and the zero-based to one-based line shift. `RuleSet.Version` is the version a verdict used.
- `structure` is the evaluator of structure rules (`kind: structure`), which judge which files and folders exist, something ast-grep cannot do because it reads one file at a time. Its interface is `Parse` a rule, `NewTree` of the files after a change, `Check` a rule against that tree and the paths the change added and deleted, and `Verify` its examples, which are lists of paths. It is pure: no I/O, no git. `rules` loads and verifies structure rules beside ast-grep rules and shares one id namespace; `check` reads the tree and the added and deleted paths from git, or from the supplied list's `path:added` and `path:deleted` lines, which is the second adapter at that seam.
- `imports` is the evaluator of import rules (`kind: imports`) and cycle rules (`kind: cycles`). Import rules judge which files a file may import, something ast-grep cannot do because it does not know where an import points. Its interface is `Parse` a rule (an edge rule with `from`, `forbid` and `allow`, or a boundary rule with a unit `match` and its `public` entries), a `Resolver` over the files of the repository and the roots that turns a `Statement` into the files it imports, `Rule.Violations` that judges those edges, and `Rule.Reason` that says why a boundary rule judged them out. It is pure: no I/O, no git, no process, and no parser. `rules` owns the extraction: it runs one embedded ast-grep rule set over the files a rule judges, with the scan scope supplied by `check`, reads the statements and the flags `type_checking`, `function_local` and `conditional` from the syntax, loads and verifies imports rules beside the others (an example is a virtual repository, staged and read by the same extraction), and returns findings as ordinary matches for `check` to adjudicate and `diag` to render. `check` owns the tree: the files that exist after the change, read once for structure and imports rules, and the `roots` of the config. It also owns the change in paths: when the change added, renamed or deleted a `.py` path, `check` passes `rules` the files before the change and the importers the change did not touch (from the worktree, or for a staged or ref run from the blobs of the index or the to-ref, through batched `git cat-file --batch` reads), so `rules` resolves each statement against both trees. A path-created match carries `Created`, which `check` uses when adjudicating it under the [import rules contract](docs/reference.md#import-rules). Statements are extracted once for both resolutions, and a change that adds, renames or deletes no `.py` path reads no unchanged file. Cycle rules (`kind: cycles`) use the same pieces: `imports.ParseCycles` reads the rule (`among` nodes, `ignores`, `skip`), `CycleRule.Graph` builds the import graph from the resolved statements and finds its strongly connected components with an iterative Tarjan, and `Graph.Cycles` names the shortest cycle through an edge. `rules` extracts and resolves every statement of the graph in the same pass as for the other rules and judges the statements of the changed files and those with a created edge; `check` reads the graph only when the change touches an import that resolves to a file of the repository, or a `.py` path, or `--legacy` asks for the cycles through the changed files. It lists the unchanged files once and, for a staged or ref run, stages them from the index or the to-ref through the same batched `git cat-file --batch` reads; no cache is kept between runs. ast-grep stays the only Python parser; resolution is Python knowledge about files and names, not about guidelines.
- `pathglob` is the one path glob (`*` within a segment, `**` across segments) shared by exclusion, structure `ignores` and imports rules.
- `diag` is the one ruff-shaped vocabulary for findings, opt-outs, legacy matches, rule faults, june's own failures and its coverage notices, and renders it as text, GitHub, GitLab, JSON or SARIF. `june verify` reuses it: a failing example is a failure that carries its file, rule and example.

## Invariants

- Path exclusions follow the [exclusion contract](docs/reference.md#excluding-paths); positional narrowing and project defaults follow [Usage](docs/reference.md#usage) and [Config file](docs/reference.md#config-file).
- Exit codes follow the [compatibility contract](COMPATIBILITY.md#exit-codes-stable).
- A structure rule judges a directory only when the change added, renamed or deleted a path under it; an edit to a file's content is not a change to structure. Anything else it finds is legacy. A structure finding has no line, so it has no opt-out comment; its rule's `ignores` is the exemption. See the [structure rules contract](docs/reference.md#structure-rules).
- A touched line is one added or edited in the post-image. With `--ignore-whitespace`, a line whose only change is whitespace (`git diff -w`) is not touched; a line with any other edit still is. Pure deletions, mode changes and pure renames touch nothing. A new file touches every line, including an untracked file in a local run.
- A match is judged on its first line only, so rules match the smallest wrong node. Import edges, finding scope and legacy reporting follow the [import rules contract](docs/reference.md#import-rules).
- Source files follow the [source-encoding contract](docs/reference.md#source-encoding).
- Coverage reporting follows the [coverage-notes contract](docs/reference.md#coverage-notes).
- If the touched set is unknowable, the exit is 2, never 0 and never every line. GitHub push base requirements follow the [CI contract](docs/reference.md#github-actions).
- Opt-out syntax, suppression limits and visibility follow the [opt-out contract](docs/reference.md#opt-outs).
- The same input yields the same exit code and the same findings; CI event context is part of that input (see [GitHub Actions](docs/reference.md#github-actions)). Output paths follow [Usage](docs/reference.md#usage). The summary's base label names the base and where it came from.
- Output is sorted, with no clock and no ANSI. The safe.directory fix may name the repository path.
- A rule fault anywhere refuses the whole run, never a partial rule set. An unsupported or unreadable ast-grep version is a rule fault.
- Nothing is fetched. The check path uses no network, model or clock.

## Where things are

- Scope inference order: [reference](docs/reference.md#usage). CLI contract: `cmd/june/main.go` (`june --help`).
- Output formats: `internal/diag`.
- Behavior by example: `internal/check/adjudicate_test.go` exercises verdict rules and summaries without git, ast-grep or rendering; the scenario tests in `internal/check` use real git and ast-grep. Rule and output tests live in `internal/rules` and `internal/diag`.
- ast-grep compatibility and the tested pin: `internal/rules/version.go`, `.ast-grep-version`, and [reference](docs/reference.md#install). Scheduled floor/latest suite runs: `.github/workflows/ast-grep-canary.yml`.
- Install and release: `install.sh`, `.goreleaser.yaml`, `.github/workflows/release.yml`, and [reference](docs/reference.md#install). GitHub Action: `action.yml` and [usage](docs/reference.md#github-actions).

## House rules

- A module earns its place by the deletion test: if complexity vanishes without it, it is a pass-through.
- A seam needs two real adapters. Touched lines (git and the supplied list) and output format are real seams; ast-grep and language are not.
- Guideline-specific Python knowledge stays in rule data.
- No registry or plugin load: extension is a closed switch and a release.
