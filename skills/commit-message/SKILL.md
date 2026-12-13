---
name: commit-message
description: Draft a Conventional Commits message for the current uncommitted changes, based on git status and git diff. Use when the user asks for a commit message or wants to describe staged or unstaged changes.
---

# Commit Message

Draft a commit message; never run `git commit` or `git add` yourself.

1. Run `git status --short` with `run_shell` to see which files changed.
2. Run `git diff --staged`; if it is empty, run `git diff` instead. Read files with `read_file` only when the diff alone does not explain the change.
3. Pick one type for the whole change:
   - `feat` new behavior, `fix` bug fix, `refactor` no behavior change, `test` tests only,
     `docs` documentation only, `build` dependencies or build files, `chore` everything else.
4. Pick a scope from the main package or directory touched (for example `mcp`, `skills`, `tui`). Omit it when the change spans many areas.
5. Write the message:

```
<type>(<scope>): <imperative summary, at most 72 characters, no trailing period>

<body: what changed and why, wrapped at 72 characters; omit for trivial changes>

<footer: BREAKING CHANGE: ... or issue references; omit when not needed>
```

6. If the changes mix unrelated concerns, say so and propose one message per commit with the files for each.
7. Reply with the message in a fenced code block, followed by one line listing any files you left out and why.
