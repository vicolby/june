# Compatibility

What june promises not to change, what it may change, and how a change is announced. VISION.md and [ARCHITECTURE.md](ARCHITECTURE.md) say what june is; this page says what you can build on.

june is at 0.x. Until 1.0, anything below can change in a minor release, and the release notes name the change. From 1.0, the sections marked **Stable** change only in a major release.

## Exit codes (Stable)

| Code | Meaning |
| --- | --- |
| `0` | No unsuppressed error-severity code finding on a touched line, non-legacy structure finding, or eligible [import finding](docs/reference.md#import-rules) or [cycle finding](docs/reference.md#cycle-rules). |
| `1` | An unsuppressed error-severity code finding on a touched line, non-legacy structure finding, or eligible [import finding](docs/reference.md#import-rules) or [cycle finding](docs/reference.md#cycle-rules). |
| `2` | No verdict: bad usage, bad rules, no base, shallow clone, missing or unsupported `ast-grep`. |

No other code is used for a verdict. Warnings, `--legacy` lines and opt-outs never change the code. A run that cannot give a verdict exits 2 and never 0.

Changed-file read failures follow the [source-encoding contract](docs/reference.md#source-encoding).

## Summary line (Stable)

A change-check verdict carries this summary. It closes the text, GitHub and GitLab output; JSON stores it in `summary`, and SARIF stores it as a tool execution notification:

```text
june: <N> error[s], <N> warning[s], <N> opt-out[s]; checked <N> file[s], <N> changed line[s][; <details>]
```

The prefix up to `changed line[s]` and the order of its fields are stable, so a script can read the counts. Details can include coverage notes, `base <label> (<source>)`, excluded-file counts, legacy counts, the number of structure directories checked, the number of import statements checked and the number of files in the import graph of a cycles rule. The base detail appears only for Git-derived scope; `--changed-lines` omits it. Details are for people: their wording can change in any minor release, and a script must not match on them. Verification has a different summary, described in [Writing rules](docs/writing-rules.md#verify-one-rule).

Rule and scope refusals omit the summary and may report multiple failures. Text failure lines read `june: error: <cause>. Fix: <instruction>`; JSON and SARIF encode failures in their documents. CLI failures, including bad usage and report-write errors, print text to stderr regardless of format. A report-write error can follow an already rendered summary.

## Output formats

- **`json` (Stable).** One document: `version` (an integer, `1`), `diagnostics`, `summary`. Each diagnostic has `kind` (`finding`, `opt-out`, `legacy`, `failure`, `notice`), `severity`, `message` and, when they apply, `file`, `line`, `column`, `rule`, `note`, `url` and, for a failing rule example, `example`: `{"list": "valid" or "invalid", "index": N}`, the example's number from one in that list of its examples file, absent when it cannot be told. A `finding` is a rule's match; a `notice` is june's own [coverage note](docs/reference.md#coverage-notes) and never a rule's finding. A notice never changes the exit code. Fields and `kind` values are only added, never renamed or removed, within a `version`; a breaking change raises `version`. Consumers must ignore unknown fields and unknown `kind` values.
- **`gitlab` Code Quality report (Stable).** `gl-code-quality-report.json` in the working directory: a JSON array of `description`, `check_name` (the rule id), `fingerprint`, `severity` and `location.path` plus `location.lines.begin`. Severity is `major` for an error, `minor` for a warning and `info` for an opt-out. The fingerprint hashes the repository-root path, the rule id, the text a person wrote (the rule's message, or an opt-out's reason) and the finding's ordinal among identical ones, so it survives edits that only move a finding to another line and GitLab can match it between pipelines. It never hashes june's own wording, so rewording a june message does not change it, and it does not depend on the working directory. SARIF `partialFingerprints` carry the same value. `content.body` carries a rule's `note` and `url` and may be reworded.
- **`sarif`.** SARIF 2.1.0 with `ruleId`, `level`, a location and `partialFingerprints`. The SARIF schema is stable; which notes and help text june adds around it is not.
- **`github`.** `::error`, `::warning` and `::notice` workflow commands followed by the plain text output. Located diagnostics have `file`, `line`, `col` and `title` (the rule id); failures and notices without a file have only `title=june`. A job summary table is appended when `GITHUB_STEP_SUMMARY` is set. The command syntax is GitHub's; the table layout can change.
- **`text`.** `path:line:col: RULE message`, one per finding, sorted, with optional indented rule details. It is meant for people. Parse `json` instead.

The GitLab report includes findings, opt-outs and notices that have a file, not legacy matches, failures or notices without a file. A clean check writes an empty array; a refusal or `june verify` writes no report. Text and JSON paths are relative to the working directory. GitHub annotations, the GitLab `location.path` and SARIF use repository-root paths; outside git the working directory is the root.

Output is sorted and carries no clock and no ANSI, so the same input gives the same bytes.

## Paths (Stable)

The repository root is the one path base for everything that affects a verdict or a report's identity. Outside git the working directory is the root. For the files a run checks, the same change and rules give the same findings and fingerprints from any directory; a run from a subdirectory checks only the changes below it.

- A rule's `files:` and `ignores:` match the path relative to the repository root.
- `--changed-lines` entries are relative to the repository root, as `git diff --name-only` prints them. From a subdirectory, entries outside it are not part of the check, but every Python entry that is not excluded and lies under the paths given must name a file at its repository-root path.
- `.june/config.yml` `rules` and `exclude`, and the default rules directory, are relative to the repository root.
- The GitLab `location.path`, the GitHub annotation file, the SARIF `uri` and every fingerprint use the repository-root path.
- Text and JSON `file`, `--rules`, `--exclude` and positional paths are relative to the working directory, for people.

## Flags and commands (Stable)

`june`, `june init` (with `--ci github|gitlab`), `june verify`, `june new` and `june --version` and their flags are listed in the [reference](docs/reference.md#usage). That `june init` exists, writes the layout in [Rules layout](#rules-layout-stable) and takes `--ci` is Stable; the contents of the files it and `june new` write are not. A flag is not renamed or removed, and its meaning does not change, within a major version. New flags and new values of `--format` can be added in a minor release. `june --help` output is for people and can change.

Command namespace:

- The commands are `init`, `verify` and `new`. A first argument starting with a lowercase letter and containing only lowercase letters and dashes that is not one of them is refused with exit 2 and `unknown command X; to check a path named X, write ./X`. Those words are reserved so a new command is a minor release. Paths with a `.` or `/` and positional arguments after flags are interpreted as paths; flags and their values still follow the [usage rules](docs/reference.md#usage).
- `--base` with `--changed-lines` is refused with exit 2. `--version` with any other argument is refused with exit 2.
- Both long-flag spellings documented in [Usage](docs/reference.md#usage) are Stable.
- The first line of `june --version` is `june X.Y.Z` (`june dev` for a build without a release version) and is Stable: scripts, the Homebrew formula test and the release checks read it. Any further lines are for people.

## Environment variables (Stable)

Read as documented, and stable:

| Variable | Read for |
| --- | --- |
| `GITHUB_ACTIONS`, `GITHUB_EVENT_NAME`, `GITHUB_EVENT_PATH`, `GITHUB_BASE_REF`, `GITHUB_STEP_SUMMARY` | Detecting GitHub Actions, the pull request or merge group base, and the job summary. |
| `GITLAB_CI`, `CI_MERGE_REQUEST_EVENT_TYPE`, `CI_MERGE_REQUEST_DIFF_BASE_SHA` | Detecting GitLab CI and the merge request base. |
| `PRE_COMMIT`, `PRE_COMMIT_FROM_REF`, `PRE_COMMIT_TO_REF` | The pre-commit scope. |

The install script reads `JUNE_VERSION`, `JUNE_INSTALL_DIR`, `JUNE_OS`, `JUNE_ARCH`, `JUNE_INSTALL_AST_GREP`, `JUNE_VERIFY` and `JUNE_RELEASES_URL` ([reference](docs/reference.md#install)). june does not read any other variable of its own. It drops the git variables that change what a diff means (`GIT_DIFF_OPTS`, `GIT_EXTERNAL_DIFF` and the `GIT_*_PATHSPECS` family) before it runs git. How june infers the base from these is covered by the scope order in the [reference](docs/reference.md#usage); a vendor adding a variable never changes a verdict.

## Integrations (Stable)

- **GitHub Action** (`vicolby/june`, `action.yml`). Inputs `version`, `rules` and `base`, each optional and defaulting to an empty string. An input is not renamed or removed and keeps its meaning: `rules` is `--rules`, `base` is `--base`, and empty means the repository configuration and the inferred base. Without `version`, a ref that starts with `vX.Y.Z`, such as a release or pre-release tag (`v1.0.0-rc.1`), installs that release with the leading `v` removed; any other ref (a branch, a commit SHA, `v1`) is refused until `version` is set to `X.Y.Z`. Pinning to a release tag stays supported; new inputs can be added in a minor release.
- **pre-commit hook** (`.pre-commit-hooks.yaml`). The hook id is `june`, with `language: system` (june is installed beforehand), `types: [python]`, `pass_filenames: false` and the stages `pre-commit`, `pre-merge-commit`, `pre-push` and `manual`. The hook's arguments are june's flags. A stage can be added in a minor release.
- **Release assets.** Each release at `https://github.com/vicolby/june/releases` attaches `june_<version>_<os>_<arch>.tar.gz` (`os` is `darwin` or `linux`, `arch` is `amd64` or `arm64`; the archive holds `june` at its top level), `checksums.txt`, `checksums.txt.sigstore.json` and `install.sh`. Names and layout stay; a platform can be added in a minor release. The install script's environment variables are listed under [Environment variables](#environment-variables-stable).

The action, hook and install script are versioned with june, and their other contents (the steps an action runs, the install script's messages, `.sbom.json` and attestation files) are not Stable.

## Rules layout (Stable)

- `.june/rules/*.yml` or `*.yaml`: one ast-grep rule per file directly in the directory, `language: python`, one [structure rule](#structure-rules-not-stable) (`kind: structure`), one [imports rule](#import-rules-not-stable) (`kind: imports`), or one [cycles rule](#cycle-rules-not-stable) (`kind: cycles`). The filename need not match the rule id. `--rules DIR` replaces the directory and may repeat.
- `.june/rules/rule-tests/<id>-test.yml`: one YAML document with the rule's exact `id` and non-empty `valid` and `invalid` lists of source snippets. Examples are checked before any verdict; see [Writing rules](docs/writing-rules.md#anatomy-of-a-rule).
- `.june/rules/utils/*.yml` or `*.yaml`: shared utility rules, used with `matches`.
- `.june/config.yml`: optional `rules`, `base`, `exclude` and `roots` defaults, resolved from the repository root, following the [config file](docs/reference.md#config-file) and the [exclusion contract](docs/reference.md#excluding-paths). Unknown keys are refused, and so is `.june/config.yaml`: the file is only ever `config.yml`, and the refusal says to rename it. `june init [--ci github|gitlab]` writes the starter layout and one CI snippet, create-only; see [Setting up](docs/reference.md#setting-up). Positional paths (`june [paths]`) narrow a check to files and directories relative to the working directory, spelled as the repository spells them.

The supported rule keys (`usedKeys`) and example fields (`exampleDoc`) are defined in [internal/rules/rules.go](internal/rules/rules.go). Their names and meanings are stable. Every rule other than a utility rule must set `severity` to `error` (fails the check) or `warning` (reports only); a missing value, `info`, `hint`, `off` or any other value is refused at load and verify time, naming the rule. Rule keys june does not use are refused by name; support for additional keys can be added in a minor release. With the same ast-grep version, a rule set that verifies keeps verifying within a major version.

## Structure rules (not Stable)

A rule file with `kind: structure` is judged by june itself over the file tree; its keys, examples and behavior are described in the [reference](docs/reference.md#structure-rules). This kind is new and is not Stable: its schema (`match`, `ignores`, `require`, `allow`, `extra`, `forbid`), the `path:added` and `path:deleted` lines of `--changed-lines`, and the wording of its findings can change in any release before 1.0, and the release notes name the change. What already holds, because it is the contract of every rule:

- `id`, `severity`, `message`, `note` and `url` mean what they mean for an ast-grep rule, and the id namespace is shared.
- A finding is a `finding` in JSON with `rule` and a `file` that is the path of a directory (the matched directory when a required path is missing) or of an added path; `line` and `column` are `1`. It is an annotation, a SARIF result and a GitLab Code Quality entry like any finding, and its fingerprint hashes the repository-root path, the rule id and the text a person wrote: the rule's message and the missing, unexpected or forbidden path. It does not hash june's own words.
- A directory the change did not touch, and an entry the change did not add, never fail and never change the exit code: they are listed only with `--legacy`. A file name that `forbid` rejects fails only on a file the change adds; the same name on an existing file is listed only with `--legacy`.
- An example is a list of paths, and a rule whose examples misbehave is refused, with the same `example` field in the JSON diagnostics.

## Import rules (not Stable)

A rule file with `kind: imports` is judged by june itself over import statements and the repository file tree; its keys, examples and behavior are described in the [reference](docs/reference.md#import-rules). This kind is new and is not Stable: its schema, the `roots` key of `.june/config.yml`, the resolution of an import to a file, which edges count as created by a change, the use of the `path:added` and `path:deleted` lines of `--changed-lines` by import rules, the virtual-repository examples (`files`, `reports`), the `june/imports` coverage notice and the wording of its findings can change in any release before 1.0, and the release notes name the change. What already holds, because it is the contract of every rule:

- `id`, `severity`, `message`, `note` and `url` mean what they mean for an ast-grep rule, and the id namespace is shared.
- A finding is a `finding` in JSON with `rule`, the `file` of the importing file and the `line` and `column` of the first character of the import statement. It is an annotation, a SARIF result and a GitLab Code Quality entry like any finding, and its fingerprint hashes the repository-root path, the rule id and the text a person wrote: the rule's message and the files imported. It never hashes the line or june's own words.
- Finding eligibility, legacy scope and supplied path changes follow the [import rules contract](docs/reference.md#import-rules); suppression follows the [opt-out contract](docs/reference.md#opt-outs).
- Imports that resolve to no file of the repository are not edges. A root that june cannot use is a warning with the code `june/imports`, and never changes the exit code.
- An example is a `files` map, and a rule whose examples misbehave is refused, with the same `example` field in the JSON diagnostics.

## Cycle rules (not Stable)

A rule file with `kind: cycles` is judged by june itself over the import graph of the repository; its keys, examples and behavior are described in the [reference](docs/reference.md#cycle-rules). This kind is new and is not Stable: its schema (`among`, `ignores`, `skip`), the definition of a node, which edges count as the change's, when the whole repository is read, the shortest-cycle text of a finding, the `cycles: N files in the import graph` summary detail and the virtual-repository examples can change in any release before 1.0, and the release notes name the change. It shares the resolution of an import to a file, the `roots` key and the `june/imports`, `june/encoding` and `june/parse` coverage notices with [import rules](#import-rules-not-stable). What already holds, because it is the contract of every rule:

- `id`, `severity`, `message`, `note` and `url` mean what they mean for an ast-grep rule, and the id namespace is shared.
- A finding is a `finding` in JSON with `rule`, the `file` of the importing file and the `line` and `column` of the first character of the import statement. It is an annotation, a SARIF result and a GitLab Code Quality entry like any finding, and its fingerprint hashes the repository-root path, the rule id and the text a person wrote: the rule's message and the cycle. It never hashes the line or june's own words.
- A cycle that the change did not touch never fails and never changes the exit code: it is listed only with `--legacy`. A coverage notice for a file the graph could not read, or a root that resolves nothing, never changes the exit code either.
- A change that adds an edge on a cycle fails, including a second edge inside a cycle that already exists. Suppression follows the [opt-out contract](docs/reference.md#opt-outs).
- An example is a `files` map, and a rule whose examples misbehave is refused, with the same `example` field in the JSON diagnostics.

## Rule ids (Stable)

A rule id is the contract between a rule file, its sidecar, an opt-out comment, a finding and a report. june never renames one and never reuses one for a different meaning. Ids must be unique ignoring case. The reserved namespace follows the [reference](docs/reference.md#rules). june's own codes are `june/encoding`, `june/parse` and `june/opt-out`, and `june/imports` for the coverage notice of [import rules](#import-rules-not-stable) and [cycle rules](#cycle-rules-not-stable), which are not Stable; the others are Stable and appear wherever a rule id does (`rule` in JSON, `check_name` in GitLab, `ruleId` in SARIF, the annotation `title` in GitHub). New codes may be added in that namespace in a minor release. The `june new` id syntax is documented in [Writing rules](docs/writing-rules.md#scaffold). Ids in your rules directory are yours: renaming one breaks the opt-outs and the report fingerprints that name it, so retire an id instead of reusing it.

## Opt-outs (Stable)

The opt-out syntax, suppression limits and malformed-comment behavior documented in the [reference](docs/reference.md#opt-outs) are stable.

## Tool versions

Required tools and ast-grep version validation are documented in the [reference](docs/reference.md#install); the floor is defined by `MinVersion` in `internal/rules/version.go`, and the tested version by `.ast-grep-version`. Each release names the ast-grep version it was tested with, and CI runs the suite against the floor and the newest release every week. Raising the floor is a minor release before 1.0 and a major release after. A new ast-grep release that changes what a rule matches is not a june change; the pin in `.ast-grep-version` is where june moves to it.

## What 1.0 freezes

At 1.0 the **Stable** items above are frozen until 2.0. Not frozen: the wording of messages, notes and coverage notes, `text` layout, `--help`, the GitHub job summary table, what a refusal says after `Fix:`, generated file contents (including those written by `june init` and `june new`), and anything under `internal/`, which is not an API. The tool-version policy above governs changes to the ast-grep floor.

## How the promise is checked

Each stable surface has a test: the exit codes and summary in `internal/check`, the formats in `internal/diag`, rule layout and sidecars in `internal/rules`. CI runs the suite with the race detector on Linux and macOS, runs the parsers' fuzz targets weekly, and runs the binary on a real GitHub Actions runner against a fixture repository, reading the annotations back through the API (`testdata/e2e/run.sh github`).

The automated june CI check for GitLab simulates merge request pipeline variables (`testdata/e2e/run.sh gitlab`). At each release bump, manually run a real GitLab pipeline in the `gimmefear/test-june` project using the release being checked. Open a merge request that adds a mutable default argument and confirm the job fails with exit 1 and the merge request shows one Code Quality finding for `PY012`. This real GitLab check is manual, not an automated june CI job.
