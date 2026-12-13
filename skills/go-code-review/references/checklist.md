# Go Code Review Checklist

## 1. Architecture & Layer Boundaries
- `internal/core/**` imports only Go stdlib (excluding `os`, `os/exec`, `net`, `net/http`, `syscall`) and `internal/core/**`.
- `internal/presentation/**` never imports `internal/infrastructure/**`, `internal/core/port/**`, or vendor SDKs.
- `internal/infrastructure/**` never imports `internal/presentation/**`.

## 2. Error Handling & Resource Safety
- Every returned error is checked or explicitly justified; wrap errors with `%w` when callers may match them.
- Opened files, `os.Root`, `io.ReadCloser`, and `context.CancelFunc` are always closed/canceled on all return paths.
- Validate user/tool inputs early (empty strings, path traversal, nil pointers).

## 3. Concurrency & Context
- Shared mutable state is protected by a mutex or confined to a single goroutine.
- Long-running operations accept and honor `context.Context` cancellation.
- Goroutines have clear lifetimes and cannot leak on error or cancellation.

## 4. Tests & Maintainability
- New behavior has focused unit tests covering happy paths and failure cases.
- Tests avoid network calls and external side effects by injecting fakes or using `t.TempDir()`.
