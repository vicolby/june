# june reference

The full contract: commands and flags, configuration, rules layout, severity and opt-outs, output, exit codes, promises, comparison, release verification and CI setup. The short intro is in the [README](../README.md).

Version 1 checks Python only: files ending in `.py`. `.pyi` stubs and scripts with no extension (even with a Python shebang) are not read. [Structure rules](#structure-rules) judge which files and folders exist, whatever the files are, and [import rules](#import-rules) and [cycle rules](#cycle-rules) judge which files a Python file may import.

## Promises

- **No telemetry.** june collects and sends no usage data, crash reports or identifiers.
- **No network on the check path.** `june`, `june verify` and `june new` open no network connection. The binary imports no HTTP or socket package, and runs only `git` and `ast-grep` as local subprocesses. Checked by running a check and `june verify` with network access denied: both gave their normal verdict.
- Network is used only to install: `install.sh` downloads the release, `JUNE_INSTALL_AST_GREP=1` runs `npm`, and the GitHub Action does both. The promise covers june's own code; it was not audited for `git` or `ast-grep`, though the sandboxed run above included both.

## Why june

The comparison below focuses on [code rules](../README.md#features), as of the versions current when this was written. For directory layout checks, see [structure rules](#structure-rules).

| | june | ruff + reviewdog | Semgrep with a baseline |
| --- | --- | --- | --- |
| Rules | Yours, in YAML, each verified against examples. | Ruff's built-in rules; ruff has no user-defined rules. | Yours or the registry's, in YAML. |
| Old violations | Only touched lines can fail; [`--legacy`](#usage) can list untouched findings as information. | reviewdog filters findings to the diff when configured to; ruff itself reports the whole file. | `--baseline-commit` reports findings new since that commit, compared by finding, not by line. |
| Rule quality | A rule whose examples misbehave is refused. | Not applicable. | Rule tests are optional (`semgrep --test`). |
| Network | None on the check path. | None for ruff; reviewdog's [default local reporter](https://github.com/reviewdog/reviewdog#reporter-local--reporterlocal-default) filters locally without posting to a forge. Forge API reporters use the network. | Registry rules, metrics and version checks use the network; avoid those requests with local rules and `--metrics=off --disable-version-check` ([CLI reference](https://docs.semgrep.dev/cli-reference)). |

Pick ruff for the standard Python lint rules, and Semgrep for a large shared rule registry or taint analysis. Pick june when the rules are your own guidelines, an AI agent has to fix their failures, and the gate must be the same everywhere. Code rules check Python only in version 1.

## Install

june needs Git to locate repository defaults, including with `--changed-lines`, `verify` and `new`. It also needs `ast-grep` 0.51.1 or newer on `PATH`, reporting a numeric `X.Y.Z` release; prerelease and other suffixes are refused. A check or `june verify` with an older or unreadable version exits 2 with the fix. 0.51.3 is the tested version, and `june --version` and a successful `june verify` print the one in use. See [Rules](#rules) to supply your own rules.

**Homebrew.** Installs `june` and Homebrew's current `ast-grep`.

```sh
brew install vicolby/tap/june
```

**Install script.** Installs the release binary after a sha256 check. In CI, pin the script and `JUNE_VERSION` to the same [release](https://github.com/vicolby/june/releases) that lists `install.sh` among its assets (replace `X.Y.Z`):

```sh
curl -fsSL https://github.com/vicolby/june/releases/download/vX.Y.Z/install.sh | JUNE_VERSION=X.Y.Z sh
```

| Variable | Meaning |
| --- | --- |
| `JUNE_VERSION` | Release, with or without `v`. Default: latest. Always set it in CI. |
| `JUNE_INSTALL_DIR` | Binary dir. Default: `/usr/local/bin` as root, else `$HOME/.local/bin`. |
| `JUNE_OS`, `JUNE_ARCH` | Override platform: `linux`/`darwin`, `amd64`/`arm64`. |
| `JUNE_INSTALL_AST_GREP` | `1` also installs the tested ast-grep version above with `npm install --global @ast-grep/cli@<version>`. |
| `JUNE_VERIFY` | `1` enables release authentication as described below. Default: sha256 check only. |
| `JUNE_RELEASES_URL` | Default: `https://github.com/vicolby/june/releases`. |

The script is plain POSIX [`install.sh`](../install.sh); read it before piping to `sh`.

**Release archive.** Each release attaches `june_<version>_<os>_<arch>.tar.gz` (`darwin`/`linux`, `amd64`/`arm64`), `checksums.txt` and `install.sh`. The archive has no top-level directory: it holds `june`, not `ast-grep`.

**Verify a release.** The sha256 check in `install.sh` catches corruption only, because `checksums.txt` comes from the same release as the archive. Releases are also signed by the release workflow: `checksums.txt` carries a keyless cosign signature (`checksums.txt.sigstore.json`), each archive has a build provenance attestation and an SPDX SBOM (`<archive>.sbom.json`). Verify with either tool (replace `X.Y.Z`, platform and arch):

```sh
version=X.Y.Z
archive="june_${version}_linux_amd64.tar.gz"
identity="https://github.com/vicolby/june/.github/workflows/release.yml@refs/tags/v${version}"
subjects=$(gh attestation verify "$archive" --repo vicolby/june \
  --cert-identity "$identity" --source-ref "refs/tags/v${version}" \
  --format json --jq '.[].verificationResult.statement.subject[] | [.name, .digest.sha256] | @tsv') &&
  printf '%s\n' "$subjects" | awk -v f="$archive" -v d="$(sha256sum "$archive" | cut -d ' ' -f 1)" \
    '$1 == f && $2 == d { found = 1 } END { exit !found }'

cosign verify-blob --bundle checksums.txt.sigstore.json \
  --certificate-identity "$identity" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com checksums.txt
```

The gh command requires a signed subject with the requested archive name and digest. For cosign, also compare the archive's sha256 against its exact filename in the verified `checksums.txt`. On macOS, use `shasum -a 256` in place of `sha256sum`.

`JUNE_VERIFY=1 sh install.sh` authenticates the requested version's release workflow and archive using `gh` when installed, otherwise `cosign`. Missing tools, failed verification or a checksum mismatch stop installation; a failed `gh` verification does not fall back to `cosign`. Releases before the first signed one have no signature, so verification fails for them.

## Usage

```text
june [--format FORMAT] [--legacy] [--ignore-whitespace] [--rules DIR]... [--exclude GLOB]... [--base REF | --changed-lines FILE] [PATH]...
june init [--ci github|gitlab]
june verify [--rules DIR]... [--rule ID] [--format FORMAT]
june new [--rules DIR] RULE
june --version
june --help | -h
```

| Flag | Meaning |
| --- | --- |
| `PATH` | Narrow the check to these files and directories, relative to the working directory. Paths must match the repository spelling; case and symlinks are not normalized. Paths left out by narrowing are not counted as excluded. An absolute path, a path that does not exist, or a path that lies outside the working directory exits 2. Flags must precede paths; prefix paths starting with `-` with `./`. Prefix a bare lowercase first path with `./` too (`./src`, `./docs`) to avoid command dispatch. Paths with a `.` or `/` and paths after flags are interpreted as paths. |
| `--rules DIR` | Rules directory, relative to the working directory; repeatable for checks and `verify`; `new` takes one. Default: `rules` in `.june/config.yml`, else `.june/rules`. |
| `--ci PROVIDER` | With `june init`: write `github` (default) or `gitlab` CI configuration. |
| `--base REF` | Judge lines changed since the merge base of `REF` and `HEAD`. Exclusive with `--changed-lines`: giving both exits 2. |
| `--changed-lines FILE` | Judge lines listed in `FILE`, one `path:7` or `path:7-12` per line, and for [structure rules](#structure-rules), [import rules](#import-rules) and [cycle rules](#cycle-rules) `path:added` or `path:deleted`; `-` reads stdin. Paths are relative to the repository root, as `git diff --name-only` prints them, wherever june runs; from a subdirectory, entries outside it are not part of the check, but every Python entry that is not excluded and lies under the paths given must name a file at its repository-root path. Outside git they are relative to the working directory. |
| `--format FORMAT` | `text`, `json`, `sarif`, `github` or `gitlab`. Default: `github` under GitHub Actions, `gitlab` under GitLab CI, else `text`. `june verify` takes it too. |
| `--rule ID` | With `june verify`: check the examples of that one rule only. |
| `--exclude GLOB` | Keep paths out of the check, repeatable. Adds to `exclude` in `.june/config.yml`. |
| `--legacy` | Also list legacy violations as information only; [import rules](#import-rules) define which untouched edges are legacy, and [cycle rules](#cycle-rules) which untouched cycles. |
| `--ignore-whitespace` | Do not count a line as touched when only its whitespace changed, like `git diff -w`. Strict by default. Not valid with `--changed-lines`. |
| `--version` | Print the june and ast-grep versions. It takes no other argument: any other flag or path with it exits 2. |
| `--help`, `-h` | Print usage and flags to stdout and exit 0. |

Long flags take one or two dashes alike: `-base main` is `--base main`. Both spellings are supported. See the [command namespace contract](../COMPATIBILITY.md#flags-and-commands-stable) for reserved command names and stability guarantees.

Use a full-history git checkout.

```sh
june --rules path/to/rules --base main
june src/api tests/test_api.py   # only those paths
```

`.june/rules` and `.june/config.yml` are found at the repository root, so a run from `svc/` uses the same rules as one from the root. Outside git they resolve from the working directory. The repository root is the one path base for what decides a verdict and for a report's identity: a rule's `files:` and `ignores:`, `--changed-lines`, the GitLab report paths and every fingerprint. For the files a run checks, the same change and rules give the same findings and fingerprints from any directory; a run from a subdirectory checks only the changes below it. Text and JSON `file` paths stay relative to the working directory, for people; GitHub annotations, the GitLab report and SARIF use repository-root paths. Outside git the working directory is the root.

### Setting up

`june init` requires a git repository and sets it up at the root: `.june/rules` with a starter rule from `june new` that passes `june verify`, a commented `.june/config.yml`, one CI snippet and `.pre-commit-config.yaml` for [pre-commit](#pre-commit). By default it writes `.github/workflows/june.yml` using the [GitHub Action](#github-actions). Use `june init --ci gitlab` to write `.june/gitlab-ci.yml` instead, then add `include: [{local: .june/gitlab-ci.yml}]` to `.gitlab-ci.yml`. The snippets pin the june release of the binary that wrote them; a build without a release version writes `X.Y.Z`, to replace. Running it again preserves existing files and rules.

Without `--base` or `--changed-lines`, june infers the base, first hit wins: pre-commit refs, CI event base (see [GitHub Actions](#github-actions) and [GitLab CI](#gitlab-ci)), pre-commit staged diff, config base, upstream branch, remote default branch. The summary names the one used. When the touched lines cannot be determined (a shallow clone, say) june exits 2 and names the fix.

### Source encoding

june defaults to UTF-8 and honors a PEP 263 coding declaration (e.g. `# -*- coding: latin-1 -*-`) on the first line, or the second when the first is blank or comment-only. Supported encodings are `utf-8`, `latin-1`, `ascii` and `cp1252`; transcoding preserves line numbers.

Unsupported declarations, invalid bytes for the selected encoding, a conflicting UTF-8 byte order mark, NUL bytes, or a bare carriage return cause the file to be skipped. In text output, june prints `file:1:1: june/encoding file not scanned: <reason>` as a warning; the summary counts each skipped file as a warning and includes `N files skipped, could not be read` (`1 file` for a single skip), whatever the cause: the warning on the file says why, such as invalid bytes, a file that is not regular or one that is absent from a sparse checkout. Other files are still judged, and a skipped file never changes the exit code.

If a changed Python file cannot be read during scanning, june stops with exit 2 and reports `june: error: changed file X cannot be read. Fix: check its permissions`, where `X` is the file's path relative to the working directory.

### Coverage notes

Notes and warnings never change the exit code. Coverage notes appear in the summary in every format; SARIF carries the summary as a `note` in `runs[].invocations[].toolExecutionNotifications`.

- **Nothing checked.** When no changed `.py` file remains in scope and neither structure nor import rules judged anything, the summary includes `note: no changed Python files found`. If you expected some, check `--base` and the checkout (a `pull_request_target` checkout, say, has no diff). When any changed `.py` file was excluded, the summary carries no such note and its `N files excluded` count says what was left out; check the [exclude paths](#excluding-paths).
- **Paths left out.** In git-derived scope, changed `.py` paths that are symlinks or submodules are not read; the summary counts them as `N changed .py paths skipped, not regular files (symlink or submodule)`. A local run also counts changed paths absent from a sparse checkout as `N changed .py paths skipped, absent from sparse checkout`. Counts use `path` for a single skip. When a Python path change or a cycle rule expands the import scan, a missing, unreadable or non-regular unchanged file gets a `june/encoding` warning naming the file and the fix, and counts as a skipped file. For unreadable text, see [Source encoding](#source-encoding).
- **Import roots.** An [import rule](#import-rules) or [cycle rule](#cycle-rules) follows only imports that resolve to a `.py` file under `roots`. Notices cover judged statements on touched lines and, after a Python path change or when a cycle rule read the whole repository, statements in the expanded scan even when no edge was created, including graph files outside positional paths or the working directory. When such a statement resolves to nothing, but a file other than the importing one that it names exists under a directory above the importing file that is neither a root nor a package (it has no `__init__.py`), june prints `file:line:col: june/imports N imports resolve to nothing, but would under DIR, which is not in roots`, once, on the first such statement. When a configured root holds no file at all, it prints `june/imports roots names DIR, which holds no file in the repository`, once, on the first eligible statement. Both are warnings: they count in the summary and never change the exit code, because an edge june cannot see only costs a finding. Fix them by setting `roots` in the [config file](#config-file). An import of the standard library or of a third-party package resolves to nothing and says nothing.
- **Syntax errors.** A touched line inside a region the parser could not read gets `file:line:col: june/parse ...` as a warning, at most once per file, because rules matched only what the parser recovered there. This includes parameter lists recovered with a missing token, such as `def f(:` followed by an indented line. After a Python path change, or when a cycle rule read the whole repository, syntax errors anywhere in files of the expanded import scan also warn, even when no edge was created. Fix the syntax error.

## Rules

june ships no rules: write your own [ast-grep](https://ast-grep.github.io) rules (and [structure rules](#structure-rules) for layout, [import rules](#import-rules) for layers and [cycle rules](#cycle-rules) for circles) and select their directories through [`--rules` or repository defaults](#usage). A run with no rules stops with an error that says to supply rules. Only an error fails the check. Set each rule's severity explicitly, following the [severity contract](../COMPATIBILITY.md#rules-layout-stable).

Every rule has `valid` and `invalid` examples in `rule-tests/`. A normal run verifies the rules it loads first; run `june verify --rules DIR` in the CI of a repo that keeps its own rules. To write one, start from `june new RULE` and see [Writing rules](writing-rules.md).

A rule's optional `note` and `url` print under each of its findings and travel into the JSON, SARIF, GitHub and GitLab output. Rules can share utility rules kept in a `utils/` directory beside the rule files. `june verify --rule ID` checks one rule's examples, and `--format json` makes a failing example machine-readable, with the examples file, the rule and an `example` field holding its list (`valid` or `invalid`) and number. The rule ID namespace `june` is reserved: a rule whose ID starts with `june`, in any case, is refused when rules load, and `june new` refuses it too. june reports its own diagnostics under codes in that namespace, so they never collide with your rule IDs and cannot be opted out of. Their stable codes and report fields are defined in [Compatibility](../COMPATIBILITY.md#rule-ids-stable), and their JSON kinds in the [output contract](../COMPATIBILITY.md#output-formats).

A rule can scope itself with ast-grep's `files:` and `ignores:`, matched against the path relative to the repository root, wherever june runs, so `files: ['svc/**']` scopes the same files from `svc/` as from the root. Outside git the working directory is the root. If a file cannot be staged at its original path, a run using path-scoped rules exits 2. `june verify` refuses unsupported rule keys (such as `fix` or `labels`), naming the key, and reports bad globs against the offending rule file.

### From guideline to rule

1. `june new MY001` writes a rule and its examples that already verify.
2. Edit the pattern, the `message` (say what to do) and the `valid` and `invalid` examples together.
3. `june verify --rule MY001` until it exits 0, then `june verify` for all rules.
4. `june --rules .june/rules --base main` to see the rule on a real change.

**Drafting with an LLM.** Give the model one guideline, `june new` as the starting point and the loop below to check the draft against its examples. Prompt:

```text
Write a june rule MY001 for this guideline: "<guideline>". Run `june new MY001`, then edit
.june/rules/MY001.yml and .june/rules/rule-tests/MY001-test.yml. Write the examples first,
including the edge cases the guideline mentions. Run `june verify --rule MY001 --format json`,
read each diagnostic, fix the rule or the examples, and repeat until it exits 0.
Then run `june verify`. The message must say what to do. Do not use the keys fix or labels.
```

A human still reviews the rule and its examples: a verified rule matches its examples, not necessarily the guideline. The loop with real output is in [Writing rules](writing-rules.md#worked-example-a-model-drafts-a-rule).

### Structure rules

ast-grep reads one file at a time, so it cannot say that a file or folder must exist, or that a name must not. A rule file with `kind: structure` is judged by june itself over the file tree instead, beside the ast-grep rules in the same rules directory. This is for layout: every domain module under `app/` has `routes.py`, `schemas.py` and `service.py`, and a mirrored `tests/<module>/`; no file anywhere is named `utils.py`.

```yaml
# .june/rules/LAYOUT01.yml
id: LAYOUT01
kind: structure
severity: error
message: "A module holds routes.py, schemas.py, service.py and tests/<module>/. Fix: add the missing entry."
note: Optional text printed under each finding.
match: app/{module}/
ignores: [app/core]
require: [routes.py, schemas.py, service.py, "/tests/{module}/"]
```

A rule that forbids a name is one line, and covers the whole repository:

```yaml
# .june/rules/NOUTILS.yml
id: NOUTILS
kind: structure
severity: error
message: "Name a module after what it holds. Fix: rename utils.py."
forbid: ["utils.py"]
```

| Key | Meaning |
| --- | --- |
| `id`, `severity`, `message`, `note`, `url` | As for ast-grep rules: `severity` is `error` or `warning`, `message` is the corrective instruction. |
| `match` | A directory path relative to the repository root. Required, except for a rule that has only `forbid`, which then covers the whole repository. A rule cannot match the repository root yet. A segment `{name}` captures one directory name, so `app/{module}/` is every folder directly under `app/`. A segment is a literal or a whole `{name}`; use `ignores` for globs. |
| `ignores` | Path globs, relative to the repository root, that keep directories out of `match`, or out of a `forbid` rule that has no `match`. A glob that matches a directory also ignores the directories below it. Same glob syntax as [`exclude`](#excluding-paths). |
| `require` | Files and directories every matched directory must hold. A path is relative to the matched directory; a leading `/` makes it relative to the repository root, so `/tests/{module}/` names a path outside. A trailing `/` requires a directory (it exists when any file is below it, or when it is a submodule or nested repository). `{name}` fills in a capture of `match`, also inside a segment, as in `test_{module}.py`. |
| `allow` | Names of other entries a matched directory may hold: one name, `*` as a wildcard, a trailing `/` for a directory (`"*.md"`, `"*/"`). Only with `extra: error`. |
| `extra` | `error` makes any entry of a matched directory that is neither required nor allowed a violation. Omit it to allow other entries. |
| `forbid` | File names that no file may have, at any depth, such as `[utils.py, helpers.py]`. Each is an exact name compared with the last segment of a file's path, so `utils.py` forbids `utils.py` at the repository root and `app/orders/utils.py` alike, but not `my_utils.py`, and never a directory named `utils.py`. Without `match` it covers the whole repository; with `match`, every depth below each matched directory; `ignores` narrows it either way. |

A rule needs at least one of `require`, `extra` or `forbid`. `forbid` may be combined with the others, and is the only one that may omit `match`. An empty `forbid` list is refused, and so is an entry that is not one file name: an empty or blank name, `.` or `..`, a name with a `/` anywhere (`"a/b.py"`, `"legacy/"`), or a name with a wildcard character `*`, `?`, `[`, `]` or `\`. Keys june does not use are refused by name.

**What a change judges.** A matched directory is checked when the change added, renamed or deleted a path anywhere under it, so deleting `app/orders/service.py` checks `app/orders/`. Changes only to an external required path, such as `tests/orders/`, do not activate `app/orders/`. A rename is a delete and an add. Editing a file's content is not a change to structure. A directory the change did not touch never fails, so old violations need no cleanup and no baseline. Inside a checked directory, a missing required path fails, and so does an extra entry, but only an entry the change added: an old extra entry is not the change's to fix. The same holds from any working directory, with `--exclude` and with positional paths: a run from a subdirectory judges the changes below it. An excluded directory that cannot be read still counts as an entry, but when the verdict of a checked directory depends on what it holds, such as a required path inside it, june exits 2 instead of guessing; `--legacy` leaves out what it cannot tell.

**What `forbid` judges.** Only a path the change adds can violate `forbid`, including the new name of a rename: an existing `utils.py` never fails and needs no cleanup, and editing it is not a change to structure. With [`--legacy`](#usage), the existing entries with a forbidden name are listed as information and never change the exit code.

A finding attaches to the matched directory when a required path is missing, one finding for each, and to the added path when an entry is not allowed or a file has a forbidden name. It reads `app/orders:1:1: LAYOUT01 missing app/orders/service.py. <message>`: the location is a directory path, line 1, column 1. A forbidden name reads `app/orders/utils.py:1:1: NOUTILS forbidden app/orders/utils.py. <message>`, on the added path. With [`--legacy`](#usage), the violations the change did not cause are listed as information, and never change the exit code. Findings flow through every `--format`, with a stable [fingerprint](../COMPATIBILITY.md#output-formats) over the path, the rule id, the message and the missing, unexpected or forbidden entry. They count as errors or warnings in the summary, which also says `structure: N directories checked`.

**Examples are lists of paths.** The sidecar `rule-tests/LAYOUT01-test.yml` has the same `id`, `valid` and `invalid` as for any rule, but each example is a list of file paths forming a virtual tree in which every path is new:

```yaml
id: LAYOUT01
valid:
  - [app/orders/routes.py, app/orders/schemas.py, app/orders/service.py, tests/orders/test_service.py]
invalid:
  - [app/orders/routes.py, app/orders/schemas.py, tests/orders/test_service.py]
```

`june verify` evaluates them without ast-grep and refuses a rule whose examples misbehave, with the same diagnostics (`example` list and index in JSON). Rule ids share one namespace with ast-grep rules.

A forbid rule's examples add the same way, with every path new: `NOUTILS` with `forbid: ["utils.py"]` has the valid example `[app/orders/service.py]` and the invalid examples `[app/orders/service.py, app/utils.py]` and `[utils.py]`.

A structure finding has no line, so it has no [opt-out](#opt-outs) comment: exempt a directory with `ignores`.

**Supplying the change.** With `--base`, git tells june which paths were added and deleted, with the worktree, staged and pre-commit scopes as for any rule. `--changed-lines` cannot say that a path went away, so besides `path:7` it accepts `path:added` and `path:deleted` lines, one per path, for structure rules. A list without them judges no structure. The files that exist are read from the working tree, so run june on the tree the list describes.

### Import rules

ast-grep reads one file at a time, so it cannot say where an import points: it does not know which package a relative import climbs to, which directory `from app.orders import routes` names, or whether `routes` is a module or an attribute. A rule file with `kind: imports` is judged by june itself, beside the ast-grep rules in the same rules directory: june extracts import statements with ast-grep, resolves each against the files of the repository, and judges the resulting edges within the change scope described below. This is for layers: a service must not import its routes, the shared base must not import a module, domain must not import infra. It is also for a module's public API: other code may import a module only through its package or its `service.py`. Targets are repository paths, written as in [structure rules](#structure-rules), not dotted names.

```yaml
# .june/rules/LAYER01.yml - a service must not import its routes
id: LAYER01
kind: imports
severity: error
message: "A service must not import its routes. Fix: move what both need into models.py or schemas.py."
note: Optional text printed under each finding.
from: app/{module}/service.py
forbid: ["app/{module}/routes.py"]
```

```yaml
# .june/rules/LAYER02.yml - the shared base imports nothing above it
id: LAYER02
kind: imports
severity: error
message: "app/core must not depend on a module. Fix: pass the value in as an argument, or move the code out of core."
from: app/core/**
allow: [app/core/**]
```

```yaml
# .june/rules/API01.yml - a module's public API
id: API01
kind: imports
severity: error
message: "Import another module only through its package or service.py. Fix: import from app.<module> or app.<module>.service, or export the name there."
match: "app/{module}/"
public: [__init__.py, service.py]
ignores: [tests/**, app/main.py, app/core/**]
```

| Key | Meaning |
| --- | --- |
| `id`, `severity`, `message`, `note`, `url` | As for ast-grep rules: `severity` is `error` or `warning`, `message` is the corrective instruction. |
| `from` | The importing files: one path glob relative to the repository root, with `*` within a segment and `**` across segments. A whole segment may be `{name}`, which captures one directory or file name. A trailing `/` means the directory and everything below. Required unless the rule uses `match`. |
| `forbid` | Targets the importer must not import: path globs with the same syntax. A `{name}` must be captured by `from` and then means the same name, so `app/{module}/service.py` forbidding `app/{module}/routes.py` is about the same module. A trailing `/` means the directory and everything below. |
| `allow` | The only targets the importer may import: an edge to any other file of the repository is a violation. Same syntax as `forbid`. |
| `match` | The boundary form: the unit directory, written as in a [structure rule](#structure-rules), with literal names and whole-segment `{name}` captures and no glob characters, such as `app/{module}/`. Each directory that matches is one unit instance, so `app/orders/` and `app/payments/` are two. Exclusive with `from`, `forbid` and `allow`, and needs `public`. |
| `public` | The entries of a unit that code outside that unit may import: path globs relative to the unit, with `*` within a segment, `**` across segments and a trailing `/` for a directory and everything below, such as `[__init__.py, service.py, api/]`. No captures. At least one entry; needs `match`. |
| `ignores` | Path globs, relative to the repository root. An edge is not judged when its importer or its target matches; a glob that matches a directory also ignores everything below it. No captures. |
| `skip` | Import statements that are not edges, any of `type_checking` (inside the body of `if TYPE_CHECKING:` or `elif TYPE_CHECKING:`, also written `typing.TYPE_CHECKING`), `function_local` (inside a `def` or a `class`) and `conditional` (inside a `try` or an `if`). Default none: every import statement is an edge. Detection is by syntax: `if t.TYPE_CHECKING:` through an alias is not recognised, and `else:` of a `TYPE_CHECKING` test is not type-only. |

An edge rule needs `from` and at least one of `forbid` and `allow`; with both, an edge is a violation when it matches `forbid` or does not match `allow`. A boundary rule needs `match` and `public` and no `from`, `forbid` or `allow`: the two forms are separate rules. In YAML, quote a value that starts with `{` or holds a `{name}`: `forbid: ["app/{module}/routes.py"]` and `match: "app/{module}/"`, because `{` starts a mapping in a flow list. Empty lists, `public` without `match`, `match` without `public`, `match` together with `from`, `forbid` or `allow`, a capture that `from` does not bind, a capture that is not a whole segment, a glob that is not valid, an unknown `skip` value and keys june does not use are refused by name, whole run, as for any rule. The key `among` belongs to [cycle rules](#cycle-rules) and is refused on an imports rule, by name.

**The boundary form.** An edge from a file outside one unit instance into that unit is a violation unless the resolved target is inside `public`. Edges inside the same unit instance are never judged. Two sibling instances count as outside each other: `app/orders/` importing `app/payments/models.py` is outside, while `app/orders/routes.py` importing `app/orders/service.py` is inside. Every Python file that `ignores` does not spare is an importer, so `scripts/seed.py` and `app/main.py` are judged unless the rule says otherwise, and a target that lies in no unit instance (`app/main.py` for `app/{module}/`) is never judged. Because the target is the file an import resolves to, `public` follows the [resolution](#import-rules) below: `from app.orders import create_order` is an edge to `app/orders/__init__.py`, so naming `__init__.py` public is how a package exposes its re-exports; `from app.payments import models` is an edge to `app/payments/models.py` when that module exists (a submodule wins over a same-named attribute), and to `app/payments/__init__.py` otherwise. `skip` and `ignores` work as for an edge rule.

**What an edge is.** Only imports that resolve to a `.py` file of the repository are edges: the standard library, third-party packages and names that resolve to nothing are never judged. An import of a file by itself is no edge. The resolution is a function of the files that exist after the change:

1. A dotted name `a.b.c` maps to `a/b/c/__init__.py` or `a/b/c.py` under a root, the package first as Python does; the first root with a hit wins, and a name that no root holds is external. Roots are the `roots` of the [config file](#config-file), default the repository root, and are never guessed from the layout, so a project with a `src/` directory sets `roots: [src]`.
2. A relative import in a file starts at the directory of that file (the package of both `x.py` and `__init__.py`), goes up one directory per dot beyond the first, and resolves to nothing above the root that holds the file.
3. `import a.b.c [as d]` is an edge to the file of `a.b.c` only. The parent packages run at import time but are not edges: counting them would put every package in a cycle with its own `__init__.py`.
4. `from M import n` is an edge to the file of `M.n` when it is a module or package, otherwise to the file of `M`, where `n` is defined. A submodule wins over a same-named attribute. `from M import *` is an edge to the file of `M`.
5. A statement can yield several edges. A rule judges all of them and still reports one finding for the statement, listing the offending targets.
6. A directory without `__init__.py` is a namespace package: `import ns.sub` and `from ns import sub` resolve to `ns/sub.py`, `from ns import x` has no edge, and the directory is never a target.

Re-exports are not followed: `from app.orders import create_order` is an edge to `app/orders/__init__.py`, not to the file that defines `create_order`.

**What a change judges.** An edge is identified by the path of its importer, its statement and the file it resolves to. june judges edges in two cases:

- An edge whose statement's first line is touched, with the same rules as for any code rule (including `--ignore-whitespace`).
- An edge that a path change created on a line nobody touched. june resolves the same statement against the files before and after the change; an edge that exists only afterward is created. A file that is renamed or moved is a new path, so all of its imports are judged under the new path, the violations it already had included: `git mv app/orders/helpers.py app/core/helpers.py` with `from app.orders.models import x` in it fails `LAYER02` on line 1, though no line changed. Moving a file out of a forbidden place creates no violation, because the rule no longer judges it there. An added, renamed or deleted `.py` path can also change what an untouched statement of another file resolves to: `from app.orders import service` is an edge to `app/orders/service.py`, and once that file is deleted or renamed it is an edge to `app/orders/__init__.py`; adding `app/orders/widgets.py` retargets `from app.orders import widgets` from `__init__.py` to `widgets.py`. The new edge is judged like any other.

Both are reported on the first line of the statement, with the same finding and fingerprint. An edge on an untouched statement line that no path change created is legacy, even in a changed file: it never fails, and is listed as information with [`--legacy`](#usage) only in changed files. To clear a created edge, change the file (move it back, or change the import), set `ignores` on the rule, or use an [opt-out](#opt-outs) on the statement's first line, subject to the same suppression limit for existing and newly added comments.

A multi-line statement is judged on its first line. june reads the statements of the changed files that a rule's `from` matches (for a boundary rule, every changed file that `ignores` does not spare). When the change added, renamed or deleted a `.py` path it also reads the statements of every other such file below the working directory that is not excluded, to find the edges that path change created: a change that adds, renames or deletes no `.py` path costs what it did before. It resolves against the whole repository, whatever it reads: the files of the tree after the change (the index for a staged run, the to-ref for a ref run, the worktree otherwise). A run from a subdirectory judges only importers below it. These unchanged importers are included in [coverage notices](#coverage-notes), even when no edge was created.

A finding is one per statement and rule, on the statement's first line: `app/orders/service.py:3:1: LAYER01 imports app/orders/routes.py. <message>`. A boundary finding names the unit whose public API the import bypasses and what is public there: `app/orders/routes.py:4:1: API01 imports app/payments/models.py, outside the public API of app/payments/ (__init__.py, service.py). <message>`; a statement that reaches several units lists them all. It flows through every `--format`, with a stable [fingerprint](../COMPATIBILITY.md#output-formats) over the path, the rule id, the message and the targets, never the line, so moving the statement or respelling the same edge keeps it. The summary says `imports: N statements checked`: the statements that at least one rule judged on touched lines, and those with an edge the change created by a path.

**Examples are virtual repositories.** The sidecar `rule-tests/LAYER01-test.yml` has the same `id`, `valid` and `invalid` as for any rule, and both lists are required. Each example is a `files` map from path to source, in which every file is new and every line is touched. An invalid example may add `reports`, the exact `path:line` set it must produce; without it any finding is enough.

```yaml
id: LAYER01
valid:
  - files:
      app/orders/routes.py: "from . import service"
      app/orders/service.py: "from .models import Order"
      app/orders/models.py: ""
invalid:
  - files:
      app/orders/routes.py: ""
      app/orders/service.py: "from .routes import router"
    reports: [app/orders/service.py:1]
  - files: # the same rule, absolute spelling
      app/orders/routes.py: ""
      app/orders/service.py: "from app.orders import routes"
```

`june verify` stages each example in a directory of its own, runs the same extraction and resolution as a check (so it needs ast-grep) with the repository root as the only root, and refuses a rule whose examples misbehave, with the same diagnostics as for any rule (`example` list and index in JSON) and, when `reports` disagrees, the `path:line` the rule did report. A path that is not a clean `.py` path, a source that is not a string and a `reports` entry that is not `path:line` are refused by name. Because the root is the repository root, an example for a `src/` layout spells an absolute import with the directory, such as `from src.app.orders import routes`.

**Supplying the change.** With `--base`, git tells june which paths were added and deleted. With `--changed-lines`, the touched lines come from the list and the files that exist are read from the working tree, so run june on the tree the list describes. Line-range entries cannot say that a path came or went, so for the edges a path change created the list needs `path:added` and `path:deleted` entries, one per path, as for [structure rules](#structure-rules): a rename is the new path added and the old one deleted. A list without them judges edges on touched lines only, and misses a moved file and a retargeted import, the way it judges no structure.

### Cycle rules

An import cycle is a fact about the whole graph, not about a statement: no edge is wrong alone, and ast-grep, which reads one file at a time, cannot see one. A rule file with `kind: cycles` is judged by june over the import graph of the repository after the change, with the extraction and [resolution](#import-rules) of the import rules, and fails a change that creates a cycle.

```yaml
# .june/rules/CYC01.yml - modules must not import each other in a circle
id: CYC01
kind: cycles
severity: error
message: "Modules must not import each other in a circle. Fix: move the shared code to app/core, or import it inside the function that needs it."
among: app/{module}/
ignores: [tests/**, app/core/**]
skip: [type_checking, function_local]
```

| Key | Meaning |
| --- | --- |
| `id`, `severity`, `message`, `note`, `url` | As for ast-grep rules: `severity` is `error` or `warning`, `message` is the corrective instruction. |
| `among` | The nodes of the graph: a directory pattern, written as `match` is for an [imports rule](#import-rules), with literal names and whole-segment `{name}` captures, no glob characters and at least one capture, such as `app/{module}/`. Each directory that matches is one node, `app/orders` and `app/payments` here, and an import between two files of one node is not an edge. A file in no matching directory is no node, so an import of it or from it is never an edge: `app/main.py` for `app/{module}/`. Omit `among` for one node per file. |
| `ignores` | Path globs, relative to the repository root, as for an imports rule. An edge is not judged when its importer or its target matches, so it is no part of any cycle: ignoring `app/core/**` removes the cycles that run through the shared core. |
| `skip` | Import statements that are not edges, as for an imports rule: `type_checking`, `function_local` and `conditional`. Default none. A cycle that only exists through a function-local or `TYPE_CHECKING` import is no cycle when it is skipped. |

A cycles rule reads only these keys. `from`, `forbid`, `allow`, `match` and `public` belong to imports rules and are refused on a cycles rule by name, as are an `among` that is not a directory pattern, a capture that is not a whole segment or that is repeated, an `among` without a capture, an empty list, an unknown `skip` value and keys june does not use. Whole run, as for any rule. The id shares the namespace of every rule, and the rule needs both `valid` and `invalid` examples.

**What a cycle is.** june builds the graph from every import statement of the Python files in the repository that are not excluded, resolved as for an imports rule, with the nodes, `ignores` and `skip` of the rule. An edge lies on a cycle when its importer and its target are in the same strongly connected component of the graph (Tarjan), and are not the same node. A file that imports itself is no cycle. Re-exports are not followed, but the graph still sees a cycle through them: `app/orders/__init__.py` that re-exports from `service.py`, with `service.py` importing `from app.orders import create_order`, is `service.py -> __init__.py -> service.py`.

**What a change judges.** A change fails when it adds an edge that lies on a cycle. An edge is the change's under the same two cases as for an [imports rule](#import-rules): its statement's first line is touched, or a path change created it on a line nobody touched. A move or rename that closes a cycle fails on the moved file's untouched import line, and an added file that retargets an import does the same. A new statement in a cycle that already exists fails too: the new edge lies on a cycle, and an existing knot is no excuse for adding to it; `among`, `ignores` and `skip` are the tools for taming one. An edge on a cycle that the change did not touch is legacy: it never fails, and `--legacy` lists the cycles through the changed files as information, with the statements of the changed files that lie on one.

**Cost.** Most changes read nothing but the changed files. The whole repository is read, once per check and with no cache, only when the change touches an import statement that a cycle rule does not ignore or skip and that resolves to a file of the repository, or adds, renames or deletes a `.py` path, or when `--legacy` asks for cycles through such an untouched statement in a changed file. june extracts import statements from the Python files in the repository that `ignores` does not spare and that are not excluded. A staged or ref run reads those files from the index or the to-ref through `git cat-file --batch`, never from the worktree, which may differ. A run from a subdirectory builds the same repository-wide graph and reports findings only on statements below that directory and within positional paths. The summary says `cycles: N files in the import graph` when the graph was read.

**Findings.** A finding is one per statement and rule, on the statement's first line, and names the cycle as the nodes from the importer through the new edge and back: `app/payments/service.py:1:1: CYC01 import cycle app/payments -> app/orders -> app/payments. <message>`. It is the shortest way back from the target, so the same statement always names the same cycle. A statement with edges on several cycles lists them all, `import cycles a -> b -> a; a -> c -> a`. The fingerprint hashes the repository-root path, the rule id, the message and the cycle text, never the line. [Opt-outs](#opt-outs) work as for any rule, the summary counts the statement among the `imports: N statements checked`, and [coverage notes](#coverage-notes) apply as they do to import rules, to every file the graph read: a file that could not be read as text, one with a syntax error, and roots that resolve nothing say that an edge may be missing, and never change the exit code.

**Examples are virtual repositories,** with the same `files` map and optional `reports` as for an imports rule. Every file is new and every line is touched, so each statement on a cycle is a finding:

```yaml
id: CYC01
valid:
  - files:
      app/orders/service.py: "from app.payments import service"
      app/payments/service.py: "from app.core import db"
      app/core/db.py: ""
  - files: # a function-local import breaks the cycle, because skip leaves it out
      app/orders/service.py: "from app.payments import service"
      app/payments/service.py: "def f():\n    from app.orders import service"
invalid:
  - files:
      app/orders/service.py: "from app.payments import service"
      app/payments/service.py: "from app.orders import service"
    reports: [app/orders/service.py:1, app/payments/service.py:1]
```

`june verify` stages each example in a directory of its own and runs the same extraction, resolution and graph as a check, so it needs ast-grep.

### Config file

`.june/config.yml` holds a run's defaults (the spelling `config.yaml` is refused with a request to rename it). Every key is optional; unknown or repeated keys and extra YAML documents are errors:

```yaml
rules:            # rules directories, default .june/rules; --rules replaces them
  - .june/rules
base: origin/main # used when no --base, CI event, merge request or pre-commit scope names a base
exclude:          # see below
  - vendor
roots:            # directories that absolute imports resolve against, default the repository root
  - src
```

`rules` directories are relative to the directory that holds `.june`. An empty entry means `.june/rules`; directories that name the same location count once. `june new` requires one effective directory; with multiple configured directories, choose one with `--rules DIR`. `roots` are directories relative to the directory that holds `.june`, used to [resolve Python imports](#import-rules); an entry that is absolute, climbs out with `..` or is empty is refused, and a root that holds no file is a coverage note. A flag wins over the config: `--rules` replaces `rules`, `--base` replaces `base`, and `--changed-lines` makes `base` moot; `--exclude` adds to `exclude` (see [Excluding paths](#excluding-paths)).

### Excluding paths

Exclude generated code, vendored trees and fixtures by path, in `.june/config.yml` or with `--exclude`:

```yaml
exclude:
  - vendor
  - "**/*_pb2.py"
  - migrations/**
```

Globs in the config are relative to the directory that holds `.june`, and `--exclude` globs to the working directory: `*` stays within one path segment, `**` spans directories, a glob that matches a directory excludes everything under it, and whitespace in a glob is literal. Invalid globs are errors.

Exclusion applies during discovery, before file-existence checks or reading excluded worktree contents. Excluded files are not scanned or counted as checked, and the summary reports how many were excluded. Unreadable excluded worktree files do not refuse the run. Excluded Python paths in `--changed-lines` need not exist, but list entries must still use valid `path:7` or `path:7-12` syntax.

### Opt-outs

Opt out of one rule on a line with a reason:

```python
def tag(items, cache={}):  # june: ignore[MY001] cache is shared on purpose
```

june considers only the first `june:` marker in each Python comment; text in string literals is not an opt-out. The marker can follow another comment segment, as in `# noqa: E501  # june: ignore[MY001] reason`. On a touched line, a marker without its own `#`, such as `# type: ignore june: ignore[MY001] reason`, warns and suppresses nothing, even when there is no finding. Name exactly one loaded rule and give a nonblank reason after the `]`.

An opt-out covers exactly one finding: if a line has several findings of that rule, it suppresses none of them. The count includes existing and path-created import and cycle findings on that line, even when the existing ones are not reported. Fix a violation or split the line. The same suppression limit applies to untouched lines, whether their edges are path-created or listed with `--legacy`. A malformed comment suppresses nothing. Every opt-out on a touched line is printed and counted in the summary, including why it suppresses nothing when applicable (`june/opt-out` for a malformed comment); opt-outs on untouched lines stay silent.

## CI

### GitHub Actions

The action installs june with the [install script](#install) and the tested ast-grep, then runs june. Pin it to a release tag (replace `X.Y.Z`); that tag also picks the june version. For any other ref set `version: X.Y.Z`. Fetch full history:

```yaml
on:
  pull_request:
  merge_group:
jobs:
  june:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
        with:
          fetch-depth: 0
      - uses: vicolby/june@vX.Y.Z
```

Inputs: `rules` (default: repository config, else `.june/rules`), `base` (a git ref to judge against), `version`.

On a pull request june judges lines changed since the PR base and annotates the diff. In a merge queue (`merge_group`) it judges the group against `merge_group.base_sha`. When inferring that base, an unreadable or invalid event payload exits 2 instead of falling back to another branch; provide a readable `GITHUB_EVENT_PATH` with a valid `merge_group.base_sha`, or set `base` explicitly.

If a pull request event judges 0 changed Python lines and no import statements, june warns; if HEAD is the base, it exits 2. These safeguards also apply with an explicit base, supplied changed lines or pre-commit scopes. `pull_request_target` checks out the base branch by default, which is that case: use `pull_request`, or check out the pull request head.

Without the action, install june with `brew install vicolby/tap/june` or the install script above, and run `june`; `--base origin/main` on a push.

When `GITHUB_STEP_SUMMARY` is set, june appends a Markdown table of findings, opt-outs and run diagnostics to the job summary (at most 100 rows).

For code scanning, write SARIF and upload it; `--format sarif` prints only the log, and the job still fails on an error:

```yaml
      - run: june --format sarif > june.sarif
      - if: always()
        uses: github/codeql-action/upload-sarif@v4
        with:
          sarif_file: june.sarif
```

`--format json` prints one document of every diagnostic, for any other tool. `--format gitlab` writes the Code Quality report outside GitLab CI too (Jenkins, Buildkite, CircleCI, Azure DevOps, Bitbucket).

On `push` there is no PR base: supply one with `--base origin/main` or the [config file](#config-file), and keep `fetch-depth: 0`; otherwise june exits 2. Alternatively, run on `pull_request`.

### GitLab CI

In a merge request pipeline june judges the lines the MR changed and writes a Code Quality report (error `major`, warning `minor`, opt-out `info`). Use full clone depth; a shallow clone exits 2. `X.Y.Z` is a pinned release as above.

```yaml
june-check:
  image: node:22  # any image with git, curl and npm
  variables:
    GIT_DEPTH: 0
  rules:
    - if: $CI_PIPELINE_SOURCE == "merge_request_event"
    - if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH
  before_script:
    - curl -fsSL https://github.com/vicolby/june/releases/download/vX.Y.Z/install.sh | JUNE_VERSION=X.Y.Z JUNE_INSTALL_AST_GREP=1 sh
  script:
    # A merge request pipeline names its own base. A push is judged since CI_COMMIT_BEFORE_SHA.
    # That variable is forty zeros for a schedule, a manual run, or the first commit, which uses HEAD~1.
    - |
      if [ -n "$CI_MERGE_REQUEST_IID" ]; then
        june
      else
        base="$CI_COMMIT_BEFORE_SHA"
        if [ "$base" = "0000000000000000000000000000000000000000" ]; then
          base="HEAD~1"
        fi
        june --base "$base"
      fi
  artifacts:
    when: always
    reports:
      codequality: gl-code-quality-report.json
```

The job is named `june-check` so it does not clash with an existing `june` job; rename it freely. The MR widget compares against the latest report on the target branch, so the job also runs on the default branch. A branch pipeline has no MR base: a push is judged since `$CI_COMMIT_BEFORE_SHA`, and a schedule, a manual run, or the first commit (where GitLab sets that variable to forty zeros) is judged against `HEAD~1`. The first commit has no parent, so that pipeline still exits 2.

### Pre-commit

```yaml
repos:
  - repo: https://github.com/vicolby/june
    rev: vX.Y.Z  # a release tag, v0.3.0 or later: the first with the hook
    hooks:
      - id: june
        args: [--rules, path/to/rules]  # omit to use the configured rules
```

Install june with Homebrew. The hook runs without filenames when Python files are involved and judges the staged change against HEAD. Under `--from-ref A --to-ref B`, or a pre-push that sets them, it judges the lines that range adds. A first push of a history with a root commit sets no refs, so pre-push judges nothing; CI covers it.

## Exit codes

See the [exit-code contract](../COMPATIBILITY.md#exit-codes-stable) for verdicts and refusals, and the [summary contract](../COMPATIBILITY.md#summary-line-stable) for failure output.

Unexpected internal errors include the issue URL and june version, and ask you to report the command you ran.

## More

- [VISION.md](../VISION.md): purpose and scope.
- [docs/writing-rules.md](writing-rules.md): writing and verifying rules, including with a model in the loop.
- [ARCHITECTURE.md](../ARCHITECTURE.md): module map and invariants.
- [COMPATIBILITY.md](../COMPATIBILITY.md): what is stable, what may change and what 1.0 freezes.
- [SECURITY.md](../SECURITY.md): how to report a vulnerability.
