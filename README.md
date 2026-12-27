# june

[![ci](https://github.com/vicolby/june/actions/workflows/ci.yml/badge.svg)](https://github.com/vicolby/june/actions/workflows/ci.yml)
[![release](https://img.shields.io/github/v/release/vicolby/june)](https://github.com/vicolby/june/releases)

**Deterministic enforcement of your team's guideline rules on the code and files a change touches.**

## Motivation

Guidelines written as prose get skimmed, argued over and forgotten. june turns the guideline rules a tool can decide into CI failures that an AI agent fixes like a ruff or mypy error. The verdict is the same locally and in CI.

## Features

- **Code rules.** [ast-grep](https://ast-grep.github.io) patterns judged only on the lines a change touches: no cleanup of untouched code, no baseline file.
- **Structure rules.** Required, allowed and unexpected files and folders, plus file-name bans at any depth (`forbid: ["utils.py"]`), judged when a change adds, renames or deletes a path. See [structure rules](docs/reference.md#structure-rules).
- **Import rules.** Layer boundaries and a module's public API (`match` and `public`), resolved by june against the file tree, including imports affected by moved, added or deleted files. See [import rules](docs/reference.md#import-rules).
- **Cycle rules.** Import cycles between files or modules, judged over the repository graph. See [cycle rules](docs/reference.md#cycle-rules).
- **Your own rules.** Your team's guidelines as YAML rule files.
- **Rules are verified.** A rule whose passing and failing examples misbehave is refused.
- **Same verdict everywhere.** No network, no model: the same input gives the same result locally, in GitHub Actions and in GitLab CI.
- **Fixable by an AI agent.** Each finding carries a message that says what to do.
- **Opt-outs stay visible.** A line opts out of one rule with a written reason, and reviewers see it.
- **Many output formats.** `text`, `json`, `sarif`, `github` and `gitlab`.

## Rules

A rule is a YAML file plus examples that june verifies before it checks a change.

```yaml
# .june/rules/NOPRINT.yml
id: NOPRINT
language: python
severity: error
message: "Do not call print in library code. Fix: log with the logging module."
rule:
  pattern: print($$$ARGS)
```

```yaml
# .june/rules/rule-tests/NOPRINT-test.yml
id: NOPRINT
valid:
  - logging.info("ready")
invalid:
  - print("ready")
  - print("ready", flush=True)
```

A structure rule judges which files and folders exist:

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

An import rule judges which files may import which:

```yaml
# .june/rules/LAYER01.yml
id: LAYER01
kind: imports
severity: error
message: "A service must not import its routes. Fix: move what both need into models.py or schemas.py."
from: "app/{module}/service.py"
forbid: ["app/{module}/routes.py"]
```

See [Writing rules](docs/writing-rules.md).

## Installation

```sh
brew install vicolby/tap/june
```

Set `JUNE_INSTALL_AST_GREP=1` to also install the required ast-grep with npm.

```sh
curl -fsSL https://github.com/vicolby/june/releases/download/vX.Y.Z/install.sh | JUNE_VERSION=X.Y.Z sh
```

Flags, config, CI setup, exit codes and release verification are in the [reference](docs/reference.md).
