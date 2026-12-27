# Vision

june exists so that guideline rules a tool can decide are decided by a tool, never by an LLM's judgment.
It serves teams whose AI agents write code against shared guideline skills, and it turns each checkable rule into a deterministic CI and pre-commit failure that an agent fixes the way it fixes a ruff or mypy error.
It owns deterministic enforcement of guideline rules on the code and files a change touches.

## The skill holds only what a tool cannot check
Every rule that can be decided from a single file's syntax tree belongs in june, and the skill keeps only judgment, taste, and design guidance.
A rule is never maintained twice, once as prose and once as code.
The check never reads guideline prose and never judges what a rule means.
A rule that needs the import graph or the contents of more than one file stays in the skill or in the tool built for it, with three cross-file exceptions that june judges itself.
A rule about which files and folders exist: ast-grep cannot see it, so june evaluates it itself over the file tree, as a structure rule.
A rule about which file may import which: ast-grep cannot say where an import points, so june extracts import statements with ast-grep, resolves them against the repository file tree itself, and judges every edge the change creates, even when the changed path rather than the line created it, as an import rule.
A rule about import cycles uses those resolved imports to build the repository graph, as a [cycle rule](docs/reference.md#cycle-rules).

## Existing code never excuses a new violation
Agents imitate the code in front of them, so legacy violations teach new ones.
For code rules, june fails exactly the lines a change adds or edits, never the enclosing function or file, and no ast-grep rule widens that scope.
A structure rule has no lines: it judges a directory only when the change adds, renames or deletes a path under it, so an old violation in a directory the change left alone never fails.
An import rule judges every edge the change creates, including edges created by path changes on untouched lines; the detailed scope follows the [import rules contract](docs/reference.md#import-rules). An edge the change did not create is an old violation.
An old violation on an untouched line never fails a build.
A touched line that violates a rule always fails, however many neighbors do the same.
That strictness is the default, and a whitespace-only edit counts as a touch.
An opt-in flag, with `git diff -w` semantics, stops counting a line whose only change is whitespace, so indenting a body into a `with` does not re-blame legacy code.
Wrapping or unwrapping a signature moves code onto another line, so that line stays touched and a legacy violation there still fails.
A line with any other edit is still touched, and the flag never changes what a rule matches.
june can list old violations on untouched lines as information, and that list never fails or blocks anything.
A repo adopts june with no cleanup and no baseline file to maintain.

## Failures read like ruff
A finding names the file, line, rule id, and the corrective instruction.
An agent fixes it with no human translation, the same way it fixes ruff or mypy output.
june fixes nothing itself, so the agent always sees what was wrong.
A rule has a severity, and only an error fails the check, so a rule that is right most of the time can still ship as a warning.
Opt-outs require a written reason and stay visible to reviewers; their syntax and scope follow the [opt-out contract](docs/reference.md#opt-outs).
june runs in GitHub Actions and GitLab CI and as a pre-commit hook, with the same verdict everywhere.
In each CI it also reports findings in that CI's native format, beside the plain text.
The same input gives the same verdict on every run, with no network and no model.

## Rules are written once by a model and verified by examples
An LLM drafts a rule from guideline prose at authoring time, and the check never calls a model.
Every rule ships with passing and failing examples, and june refuses a rule whose examples do not behave.
june owns rules directly, never as configuration for another linter; see the [rule authoring guide](docs/writing-rules.md).

## Scope
june is not a linter engine, not a replacement for ruff or mypy, and not a rule marketplace.
The check path has no model.
Version 1 checks Python only; structure rules judge the paths of any file, and import and cycle rules resolve Python imports against the repository file set.
june ships no rules: the user supplies their own.
It ships through Homebrew, with ast-grep as a dependency.
It also ships as release binaries for darwin and linux, with ast-grep installed separately.
There is no pip package and no container image.
june finds the touched lines itself from git against the target branch, and also accepts a list of changed lines from the CI job or the pre-commit hook.
Reporting per-guideline coverage belongs to a later version.

A change aligns when it makes a tool-decidable rule more exact, easier for an agent to act on, or cheaper to adopt on legacy code.
A change should be resisted when it puts a model call on the check path, widens judgment beyond the change's lines, structure and import edges, rewrites code on the agent's behalf, or adds a second rule engine or a rule registry.
