package tool

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The argv for each backend is checked directly: the grep branch is code that only
// runs on a host without ripgrep, and a test cannot rely on the machine it happens
// to execute on. Both must carry the pattern through `-e`, so a pattern beginning
// with a dash is data rather than a flag.
func TestGrepArgvForBothBackends(t *testing.T) {
	rg := strings.Join(grepArgv("rg", "-x", "*.go", ".", 3), " ")
	for _, want := range []string{"rg", "-C 3", "-g *.go", "-e -x", "-- ."} {
		if !strings.Contains(rg, want) {
			t.Errorf("rg argv is missing %q: %s", want, rg)
		}
	}
	gnu := strings.Join(grepArgv("grep", "-x", "*.go", ".", 3), " ")
	for _, want := range []string{"grep", "-rnE", "-C 3", "--include=*.go", "-e -x", "-- .", "--exclude-dir=node_modules"} {
		if !strings.Contains(gnu, want) {
			t.Errorf("grep argv is missing %q: %s", want, gnu)
		}
	}
}

// The grep fallback's OUTPUT must parse: its context separator and its file:line
// shape differ subtly from ripgrep's, and a parser that only ever saw rg breaks on
// a host without it. This runs the real binary when there is one and skips
// honestly when there is not.
func TestGrepBackendOutputParses(t *testing.T) {
	path, err := exec.LookPath("grep")
	if err != nil {
		t.Skip("no grep on this host")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("alpha\nneedle one\nbeta\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("alpha\nneedle two\nbeta\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := ExecuteArgv(context.Background(), ArgvSpec{
		Argv: grepArgv("grep", "needle", "*.go", ".", 1),
		Dir:  dir,
	}, nil)
	if err != nil {
		t.Fatalf("grep via %s: %v", path, err)
	}
	if res.ExitCode == 1 {
		t.Fatalf("grep found nothing; its argv or working directory is wrong")
	}
	hits, _ := parseGrepOutput(res.Output, 10)
	if len(hits) != 1 {
		t.Fatalf("glob should have limited grep to one file, got %+v", hits)
	}
	if !strings.Contains(hits[0].Text, "needle one") {
		t.Errorf("hit text = %q", hits[0].Text)
	}
	if len(hits[0].Before) != 1 || hits[0].Before[0] != "alpha" {
		t.Errorf("leading context from grep = %+v", hits[0].Before)
	}
}
