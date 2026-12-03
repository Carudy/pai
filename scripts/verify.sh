#!/bin/sh
# verify.sh — one command for the checks a commit must pass.
#
# AGENTS.md told agents to run build, vet, gofmt, the Go suite and the browser
# harness one by one, which cost several round trips and buried the failure in
# output. This prints only the step that failed: a green run is one line.
set -eu
cd "$(dirname "$0")/.."

step() { printf '%s: ' "$1"; }

step build
go build ./... || { echo FAILED; exit 1; }
echo ok

step vet
go vet ./... || { echo FAILED; exit 1; }
echo ok

step fmt
unformatted=$(gofmt -l ./cmd ./internal)
if [ -n "$unformatted" ]; then
    echo NEEDED
    echo "$unformatted"
    exit 1
fi
echo ok

step test
log=$(mktemp)
trap 'rm -f "$log"' EXIT
if ! go test ./... >"$log" 2>&1; then
    echo FAILED
    # Only the failing packages and their failing tests: the rest is noise.
    grep -E '^(FAIL|--- FAIL|panic:)' "$log" || cat "$log"
    exit 1
fi
echo ok

step web-js
js=$(node internal/web/app_test.js 2>&1) || { echo "$js" | tail -20; exit 1; }
echo "$(echo "$js" | tail -1)"
