# Writing rules

june runs [ast-grep](https://ast-grep.github.io) rules. Each rule is a YAML file plus examples that june verifies before it judges any code. This page is the authoring loop; the contract for what a verdict means is in the [reference](reference.md#rules).

## Scaffold

```sh
june new MY001                  # writes MY001.yml and rule-tests/MY001-test.yml in the selected directory
june new --rules rules MY001    # or into another rules directory
```

Directory selection follows the [usage](reference.md#usage) and [config](reference.md#config-file) contracts.

The scaffold is a rule that already verifies (it flags `print(...)`): edit the pattern, the message and the examples together. `june new` never overwrites a file, and an id must start with a letter or digit, followed by letters, digits, `-` or `_`. The [reserved namespace](reference.md#rules) applies to scaffold ids too.

## Anatomy of a rule

```yaml
id: MY001
language: python
severity: error
message: "Do not call print in library code. Fix: log with the logging module."
note: Printed output is lost under a service manager.   # optional
url: https://example.com/guidelines/logging             # optional
rule:
  pattern: print($$$ARGS)
```

- Set `severity` according to the [severity contract](../COMPATIBILITY.md#rules-layout-stable).
- `message` is the corrective instruction: make the finding actionable without following its URL. Say what to do, not only what is wrong.
- `note` and `url` are optional strings. They print under the finding (`  note: ...`, `  url: ...`) and travel into every format: `note` and `url` in JSON, the annotation message on GitHub, `content.body` in the GitLab report. In SARIF, `note` becomes the rule's `help` text; an absolute URI in `url` becomes `helpUri`, while other values are included in `help` text. Empty or whitespace-only values are omitted.
- `files` and `ignores` scope a rule by path, relative to the repository root wherever june runs. Keys june does not use (such as `fix` or `labels`) are refused by name, so nothing is dropped silently.

The examples sit in `rule-tests/MY001-test.yml`: every `invalid` snippet must be reported by the rule and every `valid` snippet must not be.

```yaml
id: MY001
valid:
  - logging.info("ready")
invalid:
  - print("ready")
```

## Shared utilities

A file in `utils/` beside the rule files defines a global utility rule that every rule of every `--rules` directory can use with `matches`. A utility needs an `id`, a `language` and a `rule`; it is not a rule that june runs, so it has no examples of its own, and the examples of the rules that use it verify it.

```yaml
# rules/utils/is-print.yml
id: is-print
language: python
rule:
  pattern: print($$$ARGS)
```

```yaml
# rules/MY002.yml
id: MY002
language: python
severity: error
message: "Do not call print. Fix: use logging."
rule:
  matches: is-print
```

A utility id defined twice, in the same or in two directories, is a fault.

## Verify one rule

```sh
june verify --rule MY001                 # only the examples of MY001
june verify --rule MY001 --format json   # the same, machine-readable
june verify                              # every rule, as CI does
```

Every rule file is still read, so a broken file anywhere refuses the run, but only the named rule's examples run. A failing example is reported by its number in the `valid` or `invalid` list. `--format` takes `text`, `json`, `sarif` or `github` (`gitlab` prints text, since verify has no findings). In JSON a failure names the examples file, the rule and the failing example (`example`: its `list`, `valid` or `invalid`, and its `index` from one), so a tool does not have to parse the sentence. A success has an empty `diagnostics` list and the summary.

## Structure rules

A rule about which files and folders exist cannot be an ast-grep rule, because ast-grep reads one file at a time. It is a rule file with `kind: structure`, and june judges it over the file tree. The contract (what a change judges, how findings read, `--legacy`, `--changed-lines`) is in the [reference](reference.md#structure-rules); this is the authoring loop.

```yaml
# .june/rules/LAYOUT01.yml
id: LAYOUT01
kind: structure
severity: error
message: "A module holds routes.py, schemas.py, service.py and tests/<module>/. Fix: add the missing entry."
match: app/{module}/
require: [routes.py, schemas.py, service.py, "/tests/{module}/"]
```

```yaml
# .june/rules/rule-tests/LAYOUT01-test.yml
id: LAYOUT01
valid:
  - [app/orders/routes.py, app/orders/schemas.py, app/orders/service.py, tests/orders/test_service.py]
invalid:
  - [app/orders/routes.py, app/orders/schemas.py, tests/orders/test_service.py]
```

- Each example is a list of file paths relative to the repository root, forming a virtual tree where every path is new. A `valid` tree must have no finding and an `invalid` one at least one. `june new` does not write structure rules; copy this pair.
- Say what to add in `message`: the finding already names the missing path (`missing app/orders/service.py.`) before it.
- `require` paths are relative to the matched directory; start one with `/` for the repository root, as `/tests/{module}/` does, and end one with `/` for a directory.
- To fail on stray files, add `extra: error` and list what else may be there in `allow`: `allow: [__init__.py, "*/"]` for a folder that holds a file and module folders. Only an entry the change adds fails, so adopting the rule needs no cleanup.
- There is no opt-out comment for a path. Use `ignores`, a list of globs relative to the repository root, such as `ignores: [app/core, "app/**/internal"]`.
- Cover the edge cases with examples: a module with every file (valid), one missing each required entry (invalid), the ignored folder (valid).
- To forbid a file name, add `forbid`, a list of exact file names: `forbid: [utils.py, helpers.py]`. It matches the last segment of a file's path at any depth, without wildcards, and never a directory, and a rule with only `forbid` needs no `match` and covers the whole repository; `match` and `ignores` narrow it to a subtree. Only a path the change adds can fail (a rename counts as an add), so an old `utils.py` needs no cleanup. Its examples list paths as well, all new: for `forbid: ["utils.py"]`, `[app/orders/service.py]` is valid and `[app/orders/service.py, app/utils.py]` and `[utils.py]` are invalid.

`june verify --rule LAYOUT01 --format json` reports a misbehaving example the same way as for an ast-grep rule: the examples file, the rule and `example` with its `list` and `index`. A valid example that the rule reports names the first finding in its message, such as `is reported by the rule (missing app/orders/service.py)`.

## Worked example: a model drafts a rule

A model is asked for a rule from this guideline: "library code must not call print". It drafts the rule and examples, then loops on `june verify --rule NOPRINT --format json` until it exits 0.

The first draft matches one argument only (`print($ARG)`), but an example has two:

```json
{
  "version": 1,
  "diagnostics": [
    {
      "kind": "failure",
      "severity": "error",
      "file": ".june/rules/rule-tests/NOPRINT-test.yml",
      "rule": "NOPRINT",
      "message": ".june/rules/rule-tests/NOPRINT-test.yml: rule NOPRINT invalid example #2 \"print(\\\"ready\\\", flush=True)\" is not reported by the rule. Fix: make the rule and its examples in rule-tests/NOPRINT-test.yml agree",
      "example": {
        "list": "invalid",
        "index": 2
      }
    }
  ],
  "summary": ""
}
```

Exit code 2 and a diagnostic with `file`, `rule` and `example` (the list and the example's number) tell the model exactly what to change: the pattern is too narrow for invalid example 2. It widens `print($ARG)` to `print($$$ARGS)` and runs again:

```text
june: verified 1 rule, 3 examples with ast-grep 0.51.3
```

Exit 0. Then it runs `june verify` for all rules, and `june --base main` to see the rule on a real change. Keep the loop honest by writing the examples before the pattern, and by adding an example for every edge the guideline mentions (a method named `print`, a `print` that is passed as a value).

## Errors you may meet

| Output | Meaning |
| --- | --- |
| `the rules path is a file, not a directory` | `--rules` takes the directory that holds the rule files, not one rule file. |
| `no rule has the id X (rules found: ...)` | `--rule` names a rule id that no loaded rule has. |
| `ast-grep was not found` | Install ast-grep and put it on `PATH`. Not about any rules directory. |
| `rule X has the key "fix", which june does not use` | Remove the key; put the correction in `message`. |
| `rule X has a match "..." that ...` | A structure rule's `match` is a repository-root directory path of literal names and whole-segment `{name}` captures. |
| `rule X has kind "...", which june does not accept` | `kind: structure` is the only `kind` june reads; remove it for an ast-grep rule. |
| `rule X has a forbid entry "..." that is not one file name` | A `forbid` entry is the exact name of a file, such as `utils.py`: not a path (`"a/b.py"`), not a directory (`"legacy/"`), and without wildcards (`*`, `?`, `[`, `]`, `\`). An empty `forbid` list is refused too. |
| `rule X has require, allow or extra but no match` | Only a rule with just `forbid` may omit `match`; set `match` for `require`, `allow` and `extra`. |

An explicit rules directory outside the working directory is named as you spelled it. An automatically selected directory outside the working directory is named with its absolute path.
