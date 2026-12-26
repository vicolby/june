# june

[![ci](https://github.com/vicolby/june/actions/workflows/ci.yml/badge.svg)](https://github.com/vicolby/june/actions/workflows/ci.yml)
[![release](https://img.shields.io/github/v/release/vicolby/june)](https://github.com/vicolby/june/releases)

**Deterministic enforcement of code-guideline rules on the lines a change touches.**

## Motivation

Guidelines written as prose get skimmed, argued over and forgotten. june turns the guideline rules a tool can decide into CI failures that an AI agent fixes like a ruff or mypy error. Only touched lines fail, so old code needs no cleanup, and the verdict is the same locally and in CI.

## Features

- **Only touched lines fail.** Old violations never fail a build: no cleanup, no baseline file.
- **Your own rules.** Your team's guidelines as [ast-grep](https://ast-grep.github.io) rules in YAML.
- **Rules are verified.** A rule whose passing and failing examples misbehave is refused.
- **Same verdict everywhere.** No network, no model: the same input gives the same result locally, in GitHub Actions and in GitLab CI.
- **Fixable by an AI agent.** Each finding carries a message that says what to do.
- **Structure rules.** Judge which files and folders exist, not only what the code says.
- **Opt-outs stay visible.** A line opts out of one rule with a written reason, and reviewers see it.
- **Many output formats.** `text`, `json`, `sarif`, `github` and `gitlab`.

## Rules

A rule is a YAML file plus examples that june verifies before it judges any code.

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
