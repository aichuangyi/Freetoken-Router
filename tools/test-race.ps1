# Data race detection helper for FreeToken Router.
#
# The Go race detector needs cgo, which needs a C toolchain (gcc).
# This script locates a gcc, turns CGO on, and runs `go test -race`.
#
# Lookup order:
#   1. gcc already on PATH (wins)
#   2. %LOCALAPPDATA%\ftr-toolchain\mingw64\bin\gcc.exe  (green install, no PATH changes)
#   3. <repo>\.toolchain\mingw64\bin\gcc.exe             (repo-local install)
#
# Getting a compiler (no admin rights needed): MinGW-w64 from
#   https://github.com/brechtsanders/winlibs_mingw/releases
#   -> winlibs-x86_64-posix-seh-gcc-*-mingw-w64ucrt-*.zip
#   -> extract, move the inner "mingw64" folder to %LOCALAPPDATA%\ftr-toolchain\mingw64
#
# Known harmless warning under cgo: "ld.exe: .rsrc merge failure: multiple
# non-default manifests" - the runtime resource file (rsrc_windows_amd64.syso)
# carries its own manifest and cgo adds another one. Linking still succeeds and
# the race build is valid; release builds (CGO_ENABLED=0) are unaffected.

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root

function Find-Gcc {
    $onPath = Get-Command gcc -ErrorAction SilentlyContinue
    if ($onPath) { return $onPath.Source }
    $candidates = @(
        (Join-Path $env:LOCALAPPDATA 'ftr-toolchain\mingw64\bin\gcc.exe'),
        (Join-Path $root '.toolchain\mingw64\bin\gcc.exe')
    )
    foreach ($c in $candidates) {
        if (Test-Path $c) { return $c }
    }
    return $null
}

$gcc = Find-Gcc
if (-not $gcc) {
    Write-Host '[ERROR] No C compiler found. The Go race detector requires cgo + gcc.' -ForegroundColor Red
    Write-Host 'Install MinGW-w64 (green zip, no admin) from:'
    Write-Host '  https://github.com/brechtsanders/winlibs_mingw/releases'
    Write-Host 'and extract the inner "mingw64" folder to:'
    Write-Host ('  ' + (Join-Path $env:LOCALAPPDATA 'ftr-toolchain\mingw64'))
    exit 1
}

$env:PATH = (Split-Path -Parent $gcc) + ';' + $env:PATH
$env:CGO_ENABLED = '1'

Write-Host ('gcc: ' + $gcc)
& $gcc --version 2>&1 | Select-Object -First 1
Write-Host 'running: go test -race -count=1 ./...'
go test -race -count=1 ./...
$code = $LASTEXITCODE
Write-Host ('go test -race exit=' + $code)
exit $code
