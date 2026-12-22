// Package docs holds the user-facing documentation shipped inside the binary.
//
// The markdown files describe how to use PAI (not how it is implemented — the
// per-module READMEs do that). They are embedded here so a released binary
// carries them, and `pai docs` makes them readable on disk: files are written
// to <data dir>/docs (default ~/.local/share/pai/docs) so `read` can open a
// page and the user can annotate it. `pai docs sync` fetches the same version's
// docs from the release tag; a file the user edited is not overwritten unless
// forced.
package docs

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/Carudy/pai/internal/core"
	"github.com/Carudy/pai/internal/paths"
)

//go:embed index.toml *.md
var builtin embed.FS

// Entry is one user-facing document: its name (`pai docs <name>`), title, file
// name in this directory, and a one-line summary.
type Entry struct {
	Name    string `toml:"name"`
	Title   string `toml:"title"`
	File    string `toml:"file"`
	Summary string `toml:"summary"`
}

// Index is index.toml: the version this doc set belongs to and the entries.
type Index struct {
	Version string  `toml:"version"`
	Docs    []Entry `toml:"doc"`
}

func parseIndex(data []byte) (Index, error) {
	var idx Index
	if err := toml.Unmarshal(data, &idx); err != nil {
		return Index{}, fmt.Errorf("parse docs index: %w", err)
	}
	if idx.Version == "" {
		return Index{}, errors.New("docs index has no version")
	}
	seen := map[string]bool{}
	for _, e := range idx.Docs {
		if e.Name == "" || e.File == "" || seen[e.Name] || strings.ContainsAny(e.File, `/\`) || e.File != filepath.Base(e.File) {
			return Index{}, fmt.Errorf("docs index: bad entry %q", e.Name)
		}
		seen[e.Name] = true
	}
	return idx, nil
}

// Builtin returns the documentation compiled into this binary. It panics only
// when the embedded set itself is malformed, which a test guards against.
func Builtin() Index {
	data, err := builtin.ReadFile("index.toml")
	if err != nil {
		panic("docs: embedded index missing: " + err.Error())
	}
	idx, err := parseIndex(data)
	if err != nil {
		panic(err.Error())
	}
	return idx
}

// Entries lists the built-in documents in index order.
func Entries() []Entry { return Builtin().Docs }

// Dir is where docs are materialized: <data dir>/docs (default
// ~/.local/share/pai/docs). Empty when the data directory is unknown.
func Dir() string {
	d := paths.DataDir()
	if d == "" {
		return ""
	}
	return filepath.Join(d, "docs")
}

// state records the sha256 of the files last written, so a file the user edited
// is not overwritten by a later materialize or sync.
type state struct {
	Version string            `toml:"version"`
	SHA     map[string]string `toml:"sha"`
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func readState(dir string) state {
	st := state{SHA: map[string]string{}}
	data, err := os.ReadFile(filepath.Join(dir, ".state.toml"))
	if err != nil {
		return st
	}
	if _, err := toml.Decode(string(data), &st); err != nil || st.SHA == nil {
		return state{SHA: map[string]string{}}
	}
	return st
}

func writeState(dir string, st state) error {
	var b strings.Builder
	if err := toml.NewEncoder(&b).Encode(st); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, ".state.toml"), []byte(b.String()), 0o644)
}

// materialize writes files into Dir. A file is written when it is missing, when
// it still holds the content we last wrote (its sha matches the state) and the
// source differs, or when force is set. A file the user edited is skipped.
func materialize(files map[string][]byte, order []string, version string, force bool) (written, skipped []string, err error) {
	dir := Dir()
	if dir == "" {
		return nil, nil, errors.New("cannot determine the data directory")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, nil, err
	}
	st := readState(dir)
	for _, name := range order {
		want := files[name]
		path := filepath.Join(dir, name)
		cur, readErr := os.ReadFile(path)
		present := readErr == nil
		if present && string(cur) == string(want) {
			st.SHA[name] = sha256Hex(want)
			continue
		}
		if present && !force && st.SHA[name] != sha256Hex(cur) {
			skipped = append(skipped, name)
			continue
		}
		if err := os.WriteFile(path, want, 0o644); err != nil {
			return written, skipped, err
		}
		st.SHA[name] = sha256Hex(want)
		written = append(written, name)
	}
	st.Version = version
	if err := writeState(dir, st); err != nil {
		return written, skipped, err
	}
	return written, skipped, nil
}

// embeddedFiles returns index.toml and every entry file from the binary.
func embeddedFiles() (map[string][]byte, []string, error) {
	idx := Builtin()
	files := map[string][]byte{}
	order := []string{"index.toml"}
	data, err := builtin.ReadFile("index.toml")
	if err != nil {
		return nil, nil, err
	}
	files["index.toml"] = data
	for _, e := range idx.Docs {
		b, err := builtin.ReadFile(e.File)
		if err != nil {
			return nil, nil, fmt.Errorf("embedded doc %s: %w", e.File, err)
		}
		files[e.File] = b
		order = append(order, e.File)
	}
	return files, order, nil
}

// Ensure materializes the built-in docs into Dir when missing or when a file
// is still the copy we wrote (an upgrade moved the binary). A file the user
// edited is left alone and reported in skipped.
func Ensure() (written, skipped []string, err error) {
	files, order, err := embeddedFiles()
	if err != nil {
		return nil, nil, err
	}
	return materialize(files, order, Builtin().Version, false)
}

// Read returns one document by name. It prefers the user's materialized copy
// (which may be annotated); otherwise the embedded one. The name must be an
// index entry.
func Read(name string) (string, error) {
	// Materialize first so a missing file is written and a stale one (from an
	// older binary) is refreshed before it is read; a user-edited page is kept.
	// This makes `pai docs <name>` self-healing without any network call.
	_, _, _ = Ensure()
	idx := Builtin()
	for _, e := range idx.Docs {
		if e.Name != name {
			continue
		}
		if dir := Dir(); dir != "" {
			if b, err := os.ReadFile(filepath.Join(dir, e.File)); err == nil {
				return string(b), nil
			}
		}
		b, err := builtin.ReadFile(e.File)
		if err != nil {
			return "", fmt.Errorf("doc %q: %w", name, err)
		}
		return string(b), nil
	}
	names := make([]string, 0, len(idx.Docs))
	for _, e := range idx.Docs {
		names = append(names, e.Name)
	}
	return "", fmt.Errorf("no doc %q; available: %s", name, strings.Join(names, ", "))
}

// RawBase is where `pai docs sync` fetches from by default: the docs directory
// of this binary's release tag. A variable so tests can point at a local server.
var RawBase = "https://raw.githubusercontent.com/Carudy/pai/" + core.Version + "/internal/docs"

// MaxDocBytes bounds one fetched file.
const MaxDocBytes = 1 << 20

// Sync fetches the docs for this binary's version from base (RawBase when
// empty) and writes them into Dir, skipping a file the user edited unless
// force. A source whose index is for another version is refused, so new docs
// never pair with an old binary.
func Sync(ctx context.Context, client *http.Client, base string, force bool) (written, skipped []string, err error) {
	if base == "" {
		base = RawBase
	}
	base = strings.TrimRight(base, "/")
	get := func(file string) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/"+file, nil)
		if err != nil {
			return nil, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("fetch %s: %w", file, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("fetch %s: %s", file, resp.Status)
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, MaxDocBytes+1))
		if err != nil {
			return nil, fmt.Errorf("fetch %s: %w", file, err)
		}
		if len(b) > MaxDocBytes {
			return nil, fmt.Errorf("fetch %s: larger than %d bytes", file, MaxDocBytes)
		}
		return b, nil
	}
	idxData, err := get("index.toml")
	if err != nil {
		return nil, nil, err
	}
	idx, err := parseIndex(idxData)
	if err != nil {
		return nil, nil, err
	}
	if idx.Version != core.Version {
		return nil, nil, fmt.Errorf("docs source is for %s, this binary is %s", idx.Version, core.Version)
	}
	files := map[string][]byte{"index.toml": idxData}
	order := []string{"index.toml"}
	for _, e := range idx.Docs {
		b, err := get(e.File)
		if err != nil {
			return nil, nil, err
		}
		files[e.File] = b
		order = append(order, e.File)
	}
	return materialize(files, order, idx.Version, force)
}
