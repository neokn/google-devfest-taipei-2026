$ErrorActionPreference = "Stop"

$Go = if ($env:GO) { $env:GO } else { "go" }
$Gofmt = if ($env:GOFMT) {
    $env:GOFMT
} elseif ($env:GO) {
    $goDir = Split-Path -Parent $Go
    if ($goDir) { Join-Path $goDir "gofmt" } else { "gofmt" }
} else {
    "gofmt"
}
$Binary = Join-Path "bin" "goost.exe"

function Check-Go {
    $cmd = Get-Command $Go -ErrorAction SilentlyContinue
    if (-not $cmd) {
        [Console]::Error.WriteLine("goost requires Go 1.27.x; '$Go' was not found in PATH.")
        exit 1
    }
    $ver = & $Go version
    if ($LASTEXITCODE -ne 0 -or $ver -notmatch 'go1\.27(\.[0-9]+)?(\s|$)') {
        [Console]::Error.WriteLine("goost requires Go 1.27.x; found $ver")
        exit 1
    }
}

function Invoke-Build {
    Check-Go
    & $Go build -o $Binary ./cmd/goost
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
}

function Invoke-Run([string[]]$PassArgs) {
    Invoke-Build
    & ".\$Binary" @PassArgs
    exit $LASTEXITCODE
}

function Invoke-Test([string[]]$PassArgs) {
    Check-Go
    if ($PassArgs.Count -eq 0) {
        & $Go test ./...
    } else {
        & $Go test @PassArgs
    }
    exit $LASTEXITCODE
}

function Invoke-Vet([string[]]$PassArgs) {
    Check-Go
    if ($PassArgs.Count -eq 0) {
        & $Go vet ./...
    } else {
        & $Go vet @PassArgs
    }
    exit $LASTEXITCODE
}

function Invoke-Fmt {
    & $Gofmt -w .
    exit $LASTEXITCODE
}

function Invoke-Tidy {
    Check-Go
    & $Go mod tidy
    exit $LASTEXITCODE
}

function Show-Usage {
    @"
Usage: .\make.ps1 <command> [args...]

Commands:
  run [args...]   Build and run goost (e.g. .\make.ps1 run, .\make.ps1 run --web, .\make.ps1 run -p "...")
  build           Build .\bin\goost.exe
  test [args...]  Run unit tests (default: ./...)
  vet [args...]   Run go vet (default: ./...)
  fmt             Format Go files with gofmt
  tidy            Run go mod tidy
  check-go        Verify Go 1.27.x is installed
"@
}

$Command = if ($args.Count -gt 0) { [string]$args[0] } else { "help" }
$Rest = if ($args.Count -gt 1) { [string[]]$args[1..($args.Count - 1)] } else { @() }

switch ($Command) {
    "check-go" { Check-Go }
    "build"    { Invoke-Build }
    "run"      { Invoke-Run $Rest }
    "test"     { Invoke-Test $Rest }
    "vet"      { Invoke-Vet $Rest }
    "fmt"      { Invoke-Fmt }
    "tidy"     { Invoke-Tidy }
    { $_ -in @("help", "-h", "--help") } { Show-Usage }
    default {
        [Console]::Error.WriteLine("Unknown command: $Command")
        Show-Usage
        exit 2
    }
}
