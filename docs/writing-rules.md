# Writing rules

This page is the authoring loop for the [rule types introduced in the README](../README.md#features); the contract for what a verdict means is in the [reference](reference.md#rules).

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

## Import rules

A rule about which files a file may import cannot be an ast-grep rule once the import is relative or names a package: ast-grep does not know where `from ..infra import db` points, and cannot tell a submodule from a name in `from app.orders import routes`. It is a rule file with `kind: imports`, and june resolves each import statement against the files of the repository. The contract (resolution, what a change judges, notices, `roots`) is in the [reference](reference.md#import-rules); this is the authoring loop. A ban on a third-party name, such as `fastapi` inside `app/domain`, needs no resolution and stays an ordinary ast-grep rule.

```yaml
# .june/rules/LAYER01.yml
id: LAYER01
kind: imports
severity: error
message: "A service must not import its routes. Fix: move what both need into models.py or schemas.py."
from: app/{module}/service.py
forbid: ["app/{module}/routes.py"]
```

```yaml
# .june/rules/rule-tests/LAYER01-test.yml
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
  - files:
      app/orders/routes.py: ""
      app/orders/service.py: "from app.orders import routes"
```

- Each example is a virtual repository: a `files` map from a clean `.py` path to its source, in which every file is new and every line touched. A `valid` example must have no finding and an `invalid` one at least one. Add `reports: [path:line]` to an invalid example to pin the exact statements it must flag. `june new` does not write imports rules; copy this pair.
- Write the targets as repository paths, not dotted names: `app/infra/` is the directory and everything below, and `app/{module}/routes.py` uses the `{module}` that `from` captured. Quote an entry with a `{name}` inside a flow list, as above.
- Give every invalid example one spelling of the same edge: the relative import, the absolute one, `from pkg import module` and `import pkg.module`. They resolve to the same file, which is the point of the rule.
- Say what to do in `message`: the finding already names the files (`imports app/orders/routes.py.`) before it.
- `allow` is the opposite list: `from: app/core/**` with `allow: [app/core/**]` makes any edge from core to another file of the repository a violation. Standard library and third-party imports are never edges, so they need no entry.
- `ignores` spares an importer or a target (`ignores: [tests/**, app/main.py]`), and `skip: [type_checking, function_local, conditional]` leaves out the imports that do not run when the module is imported.
- The examples resolve with the repository root as the only root. For a project whose packages live under `src/`, the example paths start with `src/` and an absolute import spells it too (`from src.app.orders import routes`); the real check uses `roots: [src]` from `.june/config.yml`.
- A module's public API is the boundary form: `match` names the unit directory and `public` the entries, relative to it, that code outside the unit may import. `API01` below says "import another module only through its package or `service.py`". Imports inside one unit instance are never judged, and sibling modules count as outside each other.
- The rule needs no special keys for path changes. Finding scope, moved importers, retargeted imports and `--changed-lines` entries follow the [import rules contract](reference.md#import-rules); suppression follows the [opt-out contract](reference.md#opt-outs).

```yaml
# .june/rules/API01.yml
id: API01
kind: imports
severity: error
message: "Import another module only through its package or service.py. Fix: import from app.<module> or app.<module>.service, or export the name there."
match: "app/{module}/"
public: [__init__.py, service.py]
ignores: [tests/**, app/main.py, app/core/**]
```

```yaml
# .june/rules/rule-tests/API01-test.yml
id: API01
valid:
  - files: # a module may use all of its own files
      app/orders/routes.py: "from . import service\nfrom .models import Order"
      app/orders/service.py: ""
      app/orders/models.py: ""
  - files: # another module's package and service.py are its public API
      app/orders/routes.py: "from app.payments import create_payment\nfrom app.payments.service import charge"
      app/payments/__init__.py: ""
      app/payments/service.py: ""
invalid:
  - files:
      app/orders/routes.py: "from app.payments.models import Payment"
      app/payments/models.py: ""
    reports: [app/orders/routes.py:1]
  - files: # a submodule imported by name is the submodule, not an attribute of the package
      app/orders/routes.py: "from app.payments import models"
      app/payments/__init__.py: ""
      app/payments/models.py: ""
```

- Quote `match`: `match: "app/{module}/"`. It takes literal names and whole-segment captures only; spare paths with `ignores`, such as tests, the file that wires the routers and the shared core. `public` entries are globs relative to the unit, so `[__init__.py, service.py, api/]` also opens the `api` directory.
- Give an invalid example both spellings of the edge that matter: `from app.payments.models import Payment` and `from app.payments import models` resolve to the same file, while `from app.payments import create_payment` resolves to `app/payments/__init__.py`, which a rule that lists `__init__.py` allows.

`june verify --rule LAYER01 --format json` reports a misbehaving example like any other: the examples file, the rule and `example` with its `list` and `index`. A valid example the rule reports names the first finding, such as `is reported by the rule (app/orders/service.py:1 imports app/orders/routes.py)`, and an invalid one whose `reports` disagrees names the `path:line` the rule did report.

## Cycle rules

A rule that forbids a cycle of imports cannot be an ast-grep rule: no single file is wrong, and ast-grep reads one file at a time. It is a rule file with `kind: cycles`, and june judges it over the import graph of the repository. The contract (what a cycle is, what a change judges, what reading the whole graph costs, `--legacy`) is in the [reference](reference.md#cycle-rules); this is the authoring loop.

```yaml
# .june/rules/CYC01.yml
id: CYC01
kind: cycles
severity: error
message: "Modules must not import each other in a circle. Fix: move the shared code to app/core, or import it inside the function that needs it."
among: app/{module}/
ignores: [tests/**, app/core/**]
skip: [type_checking, function_local]
```

```yaml
# .june/rules/rule-tests/CYC01-test.yml
id: CYC01
valid:
  - files:
      app/orders/service.py: "from app.payments import service"
      app/payments/service.py: "from app.core import db"
      app/core/db.py: ""
  - files: # the function-local import is no edge, so there is no circle
      app/orders/service.py: "from app.payments import service"
      app/payments/service.py: "def f():\n    from app.orders import service"
invalid:
  - files:
      app/orders/service.py: "from app.payments import service"
      app/payments/service.py: "from app.orders import service"
    reports: [app/orders/service.py:1, app/payments/service.py:1]
  - files: # a circle of three modules
      app/orders/service.py: "from app.payments import service"
      app/payments/service.py: "from app.billing import service"
      app/billing/service.py: "from app.orders import service"
```

- Decide the node first. Without `among` every file is a node, which finds the smallest circles and flags a service and its routes that import each other. With `among: app/{module}/` the nodes are modules, an import inside one module is no edge, and the finding names modules, `app/payments -> app/orders -> app/payments`. A file outside every unit, such as `app/main.py`, is no node.
- An example is a virtual repository, as for an [imports rule](#import-rules): a `files` map in which every file is new and every line touched, so every statement on a cycle is a finding. Give an invalid example every file of the circle, and pin the statements with `reports: [path:line]`: both statements of a two-file circle are findings. A `valid` example must have no finding: a graph with no circle, or one that `ignores` or `skip` breaks.
- `ignores` takes files out of the graph, not only out of the judging: with `app/core/**` ignored, `orders -> core -> orders` is no cycle. Use it for the shared base and for tests, which may import anything. `skip: [type_checking, function_local]` is the usual way out of a real circle: import inside the function that needs it, or under `if TYPE_CHECKING:`.
- A new statement inside a circle that already exists fails too, so an old knot is quiet until someone adds to it, and `june --legacy` lists it. A rename or move that closes a circle fails on the untouched import line of the moved file.
- `june new` does not write cycles rules; copy this pair. `june verify --rule CYC01` reports a misbehaving example like any other: a valid example the rule reports names the first finding, such as `is reported by the rule (app/orders/service.py:1 import cycle app/orders -> app/payments -> app/orders)`.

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
| `rule X has a match "..." that ...` | Check the `match` syntax for [structure rules](reference.md#structure-rules) or the [imports boundary form](reference.md#import-rules), according to the rule's `kind`. |
| `rule X has kind "...", which june does not accept` | `kind: structure`, `kind: imports` and `kind: cycles` are the only `kind` values june reads; remove it for an ast-grep rule. |
| `rule X has the key "among", which belongs to kind: cycles and not to an imports rule` | An imports rule reads `from`, `forbid`, `allow`, `match`, `public`, `ignores` and `skip`; `among` defines the nodes of a [cycles rule](reference.md#cycle-rules). |
| `rule X has "forbid", which a cycles rule does not read: they belong to kind: imports` | A cycles rule reads only `among`, `ignores` and `skip` beside the shared keys; `from`, `forbid`, `allow`, `match` and `public` belong to [imports rules](reference.md#import-rules). |
| `rule X has an among "..." that ...` or `without a {name} capture` | `among` is a directory pattern of literal names and whole-segment captures, such as `app/{module}/`, with at least one capture; omit it for one node per file. |
| `rule X has neither from nor match, so it names no importing files` or `has neither forbid nor allow, so it judges nothing` | An edge rule names the importing files in `from` and what they must not, or may only, import in `forbid` or `allow`. A boundary rule uses `match` and `public` instead. |
| `rule X has public but no match`, `has a match but no public, so it judges nothing`, `has match together with from ...` or `has an empty public` | The boundary form needs both `match` (the unit directory) and a non-empty `public` (its public entries), and none of `from`, `forbid` and `allow`. Write an edge rule and a boundary rule as two rules. |
| `rule X has a match "..." with a { or } that is not a whole-segment {name} capture` or `has a public entry "..." that is not a valid glob` | Write a capture as a whole segment such as `app/{module}/`, and `public` entries as globs relative to the unit without captures. |
| `rule X has a forbid entry "..." that uses the capture {name}, which from does not capture` | A `{name}` in `forbid` or `allow` must be a whole-segment capture in `from`. |
| `rule X invalid example #N (...) is not reported by the rule` | Check the [import rule's form and resolution](reference.md#import-rules): the example must contain an edge the rule rejects, and the target file must be in `files`. |
| `rule X has a forbid entry "..." that is not one file name` | A `forbid` entry is the exact name of a file, such as `utils.py`: not a path (`"a/b.py"`), not a directory (`"legacy/"`), and without wildcards (`*`, `?`, `[`, `]`, `\`). An empty `forbid` list is refused too. |
| `rule X has require, allow or extra but no match` | Only a rule with just `forbid` may omit `match`; set `match` for `require`, `allow` and `extra`. |

An explicit rules directory outside the working directory is named as you spelled it. An automatically selected directory outside the working directory is named with its absolute path.
