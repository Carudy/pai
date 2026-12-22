package docs

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Carudy/pai/internal/core"
)

// The embedded set is well-formed and matches the binary version.
func TestBuiltinDocsValid(t *testing.T) {
	idx := Builtin()
	if idx.Version != core.Version {
		t.Fatalf("docs index version %q != binary %q", idx.Version, core.Version)
	}
	if len(idx.Docs) == 0 {
		t.Fatal("no docs in index")
	}
	for _, e := range idx.Docs {
		if _, err := builtin.ReadFile(e.File); err != nil {
			t.Errorf("doc %q: missing embedded file %s", e.Name, e.File)
		}
	}
}

func useTempData(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	return filepath.Join(dir, "pai", "docs")
}

// Ensure materializes the embedded docs; a second Ensure rewrites nothing. Read
// prefers the on-disk copy, and an edited file is left alone by a later Ensure.
func TestEnsureAndRead(t *testing.T) {
	dir := useTempData(t)
	written, skipped, err := Ensure()
	if err != nil {
		t.Fatal(err)
	}
	if len(written) != len(Entries())+1 || len(skipped) != 0 {
		t.Fatalf("first Ensure: written=%v skipped=%v", written, skipped)
	}
	for _, e := range Entries() {
		if _, err := os.Stat(filepath.Join(dir, e.File)); err != nil {
			t.Errorf("doc %s not materialized: %v", e.Name, err)
		}
	}
	if written, _, err := Ensure(); err != nil || len(written) != 0 {
		t.Fatalf("second Ensure: written=%v err=%v, want none", written, err)
	}
	target := filepath.Join(dir, Entries()[0].File)
	b, _ := os.ReadFile(target)
	if err := os.WriteFile(target, append(b, []byte("\nLOCAL NOTE\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	text, err := Read(Entries()[0].Name)
	if err != nil || !strings.Contains(text, "LOCAL NOTE") {
		t.Fatalf("Read did not prefer the on-disk copy: %v", err)
	}
	// Read materializes a missing page on its own (no network): delete one and
	// read it back.
	missing := Entries()[1]
	if err := os.Remove(filepath.Join(dir, missing.File)); err != nil {
		t.Fatal(err)
	}
	if text, err := Read(missing.Name); err != nil || strings.TrimSpace(text) == "" || !strings.Contains(text, missing.Title) {
		t.Fatalf("Read did not restore a missing page: %q, %v", text, err)
	}
	if _, err := os.Stat(filepath.Join(dir, missing.File)); err != nil {
		t.Errorf("missing page was not materialized by Read: %v", err)
	}
	_, skipped, err = Ensure()
	if err != nil {
		t.Fatal(err)
	}
	if len(skipped) != 1 || skipped[0] != Entries()[0].File {
		t.Fatalf("edited file skipped = %v, want [%s]", skipped, Entries()[0].File)
	}
}

// Sync fetches a matching version's index and docs from a server, refuses a
// mismatched version, and respects a user-edited file unless forced.
func TestSync(t *testing.T) {
	dir := useTempData(t)
	files := map[string]string{
		"index.toml": fmt.Sprintf("version = %q\n\n[[doc]]\nname = \"one\"\ntitle = \"One\"\nfile = \"one.md\"\nsummary = \"s\"\n", core.Version),
		"one.md":     "# One\nremote\n",
	}
	server := func(body map[string]string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			name := filepath.Base(r.URL.Path)
			if v, ok := body[name]; ok {
				_, _ = w.Write([]byte(v))
				return
			}
			http.NotFound(w, r)
		}))
	}

	bad := server(map[string]string{
		"index.toml": fmt.Sprintf("version = %q\n\n[[doc]]\nname = \"one\"\ntitle = \"One\"\nfile = \"one.md\"\nsummary = \"s\"\n", "v0.0.1"),
		"one.md":     "# One\n",
	})
	defer bad.Close()
	if _, _, err := Sync(context.Background(), bad.Client(), bad.URL, false); err == nil {
		t.Fatal("a docs source for another version was accepted")
	}

	srv := server(files)
	defer srv.Close()
	written, skipped, err := Sync(context.Background(), srv.Client(), srv.URL, false)
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if len(written) != 2 || len(skipped) != 0 {
		t.Fatalf("written=%v skipped=%v", written, skipped)
	}
	got, err := os.ReadFile(filepath.Join(dir, "one.md"))
	if err != nil || string(got) != files["one.md"] {
		t.Fatalf("one.md = %q, %v", got, err)
	}

	if err := os.WriteFile(filepath.Join(dir, "one.md"), []byte("# Mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, skipped, err = Sync(context.Background(), srv.Client(), srv.URL, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(skipped) != 1 {
		t.Fatalf("edited file not skipped: %v", skipped)
	}
	if written, _, err := Sync(context.Background(), srv.Client(), srv.URL, true); err != nil || len(written) == 0 {
		t.Fatalf("forced sync: written=%v err=%v", written, err)
	}
	got, _ = os.ReadFile(filepath.Join(dir, "one.md"))
	if string(got) != files["one.md"] {
		t.Fatalf("forced sync did not restore the file: %q", got)
	}
}

// A path-like entry in an index is refused (no traversal out of the docs dir).
func TestParseIndexRejectsTraversal(t *testing.T) {
	if _, err := parseIndex([]byte("version = \"v\"\n[[doc]]\nname=\"x\"\nfile=\"../etc/passwd\"\n")); err == nil {
		t.Fatal("traversal entry accepted")
	}
}
