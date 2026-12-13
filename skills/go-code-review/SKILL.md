---
name: go-code-review
description: Structured Go code review focusing on correctness, error handling, concurrency safety, and Explicit Architecture layer boundaries.
---

# Go Code Review

When reviewing Go code in this repository, follow these steps in order:

1. Load `references/checklist.md` using `load_skill_resource` before writing your review.
2. Inspect the target files (and nearby `*_test.go` files) with `list_files` and `read_file`.
3. Evaluate the code against every section of the checklist, prioritizing real bugs, boundary violations, and resource leaks over style nitpicks.
4. Report findings grouped by severity (`P1` bugs/security, `P2` design/boundary/reliability, `P3` minor improvements), citing exact file paths and line numbers, followed by concrete fixes.
