#!/usr/bin/env bash
set -euo pipefail

GO="${GO:-go}"
if [ -n "${GOFMT:-}" ]; then
  :
elif [[ "$GO" == */* ]]; then
  GOFMT="$(dirname "$GO")/gofmt"
else
  GOFMT="gofmt"
fi
BINARY="bin/goost"

check_go() {
  local ver
  ver="$("$GO" version 2>/dev/null || true)"
  if ! printf '%s\n' "$ver" | grep -Eq 'go1\.27(\.[0-9]+)?([[:space:]]|$)'; then
    echo "goost requires Go 1.27.x; found ${ver:-<not installed>}" >&2
    exit 1
  fi
}

cmd_build() {
  check_go
  "$GO" build -o "$BINARY" ./cmd/goost
}

cmd_run() {
  cmd_build
  exec "./$BINARY" "$@"
}

cmd_test() {
  check_go
  if [ $# -eq 0 ]; then
    "$GO" test ./...
  else
    "$GO" test "$@"
  fi
}

cmd_vet() {
  check_go
  if [ $# -eq 0 ]; then
    "$GO" vet ./...
  else
    "$GO" vet "$@"
  fi
}

cmd_fmt() {
  "$GOFMT" -w .
}

cmd_tidy() {
  check_go
  "$GO" mod tidy
}

usage() {
  cat <<'EOF'
Usage: ./make.sh <command> [args...]

Commands:
  run [args...]   Build and run goost (e.g. ./make.sh run, ./make.sh run --web, ./make.sh run -p "...")
  build           Build ./bin/goost
  test [args...]  Run unit tests (default: ./...)
  vet [args...]   Run go vet (default: ./...)
  fmt             Format Go files with gofmt
  tidy            Run go mod tidy
  check-go        Verify Go 1.27.x is installed
EOF
}

cmd="${1:-help}"
if [ $# -gt 0 ]; then
  shift
fi

case "$cmd" in
  check-go) check_go ;;
  build)    cmd_build ;;
  run)      cmd_run "$@" ;;
  test)     cmd_test "$@" ;;
  vet)      cmd_vet "$@" ;;
  fmt)      cmd_fmt ;;
  tidy)     cmd_tidy ;;
  help|-h|--help) usage ;;
  *)
    echo "Unknown command: $cmd" >&2
    usage >&2
    exit 2
    ;;
esac
