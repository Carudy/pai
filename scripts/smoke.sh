#!/bin/sh
# smoke.sh — run the built binary through one real instruction and check what a
# reader actually sees.
#
# Why this exists: four bugs in the 0.9.8 round were invisible to `make verify`.
# The suite asserts behaviour, not literals, so a half-finished rename printed
# `[TOOL grep]`, a struct formatted with %s printed `read {[a.go]}`, and a missing
# scan path said only "rg exited 2: no output". Every one was found by running a
# probe by hand.
#
# This is not a correctness test and it needs a provider. It answers one question:
# does the binary the user will run say something coherent? It costs one model
# call, so it is NOT part of `make verify`.
#
#   make smoke              # uses the configured provider
#   PAI_SMOKE_MODEL=kimi:k2 make smoke
#
# WHAT IT CANNOT SEE. It checks the text of one run, so it covers naming and display
# drift - a leftover tool name, a Go value printed where prose belongs, an error that
# says nothing. It cannot cover behaviour at a boundary: changedRegion returning ""
# for an edit at end-of-file passes this script, because the run never performs that
# edit. Behaviour belongs in a unit test, which can construct the exact input.
#
# One trap worth knowing, found by making this script fail on purpose: the terminal
# renders the tool NAME as an event, but an observation's header is written straight
# into history and never reaches stdout. A version that read only stdout passed
# while `[scan result]` was renamed to `[grep result]` in the source. The probe
# therefore keeps a named session and checks `session export` as well.
set -eu
cd "$(dirname "$0")/.."

step() { printf '%s: ' "$1"; }

# An isolated HOME, so the probe can never touch the real config or sessions.
home=$(mktemp -d)
bin=$(mktemp)
trap 'rm -rf "$home" "$bin"' EXIT

mkdir -p "$home/.config/pai"
if [ -z "${PAI_SMOKE_MODEL:-}" ] && [ ! -f "$HOME/.config/pai/config.toml" ]; then
    echo 'no config: set PAI_SMOKE_MODEL=provider:model, or write ~/.config/pai/config.toml' >&2
    exit 1
fi
if [ -f "$HOME/.config/pai/config.toml" ]; then
    # Reuse the real providers but never the real sessions: the store path is
    # derived from HOME, which is the temp directory.
    sed 's/^interactive *= *true$/interactive = false/' "$HOME/.config/pai/config.toml" >"$home/.config/pai/config.toml"
else
    printf 'interactive = false\n' >"$home/.config/pai/config.toml"
fi

step build
CGO_ENABLED=0 go build -ldflags='-s -w' -o "$bin" ./cmd/pai || { echo FAILED; exit 1; }
echo ok

step probe
# One instruction that must use scan, and whose answer is a fact the code holds, so
# a plausible answer is also a correct one.
#
# A named session, not --no-session: the terminal shows the tool's NAME, but the
# observation header is written straight into history and only appears in the stored
# transcript. Checking stdout alone missed a half-finished rename for exactly that
# reason.
model="${PAI_SMOKE_MODEL:-}"
set -- -s smoke -r coder
[ -n "$model" ] && set -- "$@" -m "$model"
if ! out=$(HOME="$home" "$bin" "$@" 'Use the scan tool to find where repoConvention is defined, then state the file and the exact sentence it contains. One call.' 2>&1); then
    echo FAILED
    printf '%s\n' "$out" | tail -20
    exit 1
fi
echo ok

# Both surfaces, because a reader and the model see different text: the terminal
# renders events, the transcript holds the observation strings verbatim.
plain=$(printf '%s\n' "$out" | sed 's/\x1b\[[0-9;]*m//g')
transcript=$(HOME="$home" "$bin" session export smoke --format jsonl 2>/dev/null || true)
if [ -z "$transcript" ]; then
    step checks
    echo 'MISSING the stored transcript; the probe could not be checked'
    exit 1
fi
seen=$(printf '%s\n%s\n' "$plain" "$transcript")

# Each check is a symptom of a bug that shipped once. They assert on the text a
# reader or the model sees, which is exactly what the unit tests cannot pin.
step checks
fail=0
check_absent() { # what, pattern
    if printf '%s\n' "$seen" | grep -qE "$2"; then
        echo "FOUND $1: $(printf '%s\n' "$seen" | grep -E "$2" | head -1 | cut -c1-120)"
        fail=1
    fi
}
check_present() { # what, pattern
    if ! printf '%s\n' "$seen" | grep -qE "$2"; then
        echo "MISSING $1"
        fail=1
    fi
}
# A renamed tool must not still answer to the old name or print it.
check_absent 'the old tool name' '\[TOOL grep\]|\[grep (result|payload)'
# A struct formatted with %s leaked the Go type into the operator's status line.
check_absent 'a Go struct in a status line' '\{\[|\{[A-Z][a-zA-Z]* \['
# A rejected payload must say what to send, not only what was wrong.
check_absent 'a bare "no output" error' 'exited [0-9]+: no output'
# The probe asks for scan, so the run should show it doing real work.
check_present 'a scan call' '\[TOOL scan\]|scan result'
# And it must reach an answer rather than a crash or an empty reply.
check_present 'a completed answer' 'Complete|\[PAI ✅\]'
if [ "$fail" -ne 0 ]; then
    echo
    echo '--- the run, for context'
    printf '%s\n' "$plain" | tail -40
    exit 1
fi
echo ok
