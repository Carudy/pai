package tool

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The parser is the part most likely to be wrong and the hardest to notice: a
// dropped context line reads as a correct answer. These cases are the real output
// shapes of rg and grep, including a path that contains a colon.
func TestParseScanOutput(t *testing.T) {
	// Context is printed in LINE order: the lines before a match, the match, then
	// the lines after. The fixture follows that, which is what makes it a real
	// output shape rather than one the parser happened to accept.
	output := strings.Join([]string{
		"internal/a.go:10:match one",
		"internal/a.go-11-after one",
		"--",
		"tmp/x:y.go-3-before two",
		"tmp/x:y.go:4:match two",
		"tmp/x:y.go-5-after two",
	}, "\n")
	hits, more := parseScanOutput(output, 10)
	if more {
		t.Error("two hits under a limit of ten is not truncated")
	}
	if len(hits) != 2 {
		t.Fatalf("hits = %+v", hits)
	}
	if hits[0].File != "internal/a.go" || hits[0].Line != 10 || hits[0].Text != "match one" {
		t.Errorf("first hit = %+v", hits[0])
	}
	if len(hits[0].After) != 1 || hits[0].After[0] != "after one" {
		t.Errorf("trailing context = %+v", hits[0].After)
	}
	// A path with a colon must not be split at that colon.
	if hits[1].File != "tmp/x:y.go" || hits[1].Line != 4 {
		t.Errorf("colon in path was misread: %+v", hits[1])
	}
	if len(hits[1].Before) != 1 || hits[1].Before[0] != "before two" {
		t.Errorf("leading context = %+v", hits[1].Before)
	}
}

// The limit is the tool's, not the caller's: a broad pattern stops at the bound
// and says so, instead of flooding the observation.
func TestParseScanOutputLimit(t *testing.T) {
	var lines []string
	for i := 1; i <= 30; i++ {
		lines = append(lines, "f.go:"+itoa(i)+":match")
	}
	hits, more := parseScanOutput(strings.Join(lines, "\n"), 5)
	if len(hits) != 5 || !more {
		t.Fatalf("hits=%d more=%v, want 5 and truncated", len(hits), more)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// A search is read-only and runs without a shell, so a pattern full of shell
// metacharacters is data, never a command.
func TestScanTreatsThePatternAsData(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("price: $5; rm -rf /\nplain line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The pattern is a REGEX (both backends are told so), which is why the shell
	// metacharacters are data: `;`, `$`, and `-` reach the searcher as argv and
	// never to a shell. A leading dash is the case that would break an argv built
	// without `-e`: it would be read as a flag.
	res, err := Scan(context.Background(), ScanSpec{Pattern: `\$5; rm -rf /`, Dir: dir, Context: 1, Limit: 5})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(res.Hits) != 1 || !strings.Contains(res.Hits[0].Text, "price:") {
		t.Fatalf("hits = %+v", res.Hits)
	}
	res, err = Scan(context.Background(), ScanSpec{Pattern: "-rf", Dir: dir, Limit: 5})
	if err != nil {
		t.Fatalf("a leading-dash pattern is data: %v", err)
	}
	if len(res.Hits) != 1 {
		t.Fatalf("leading-dash hits = %+v", res.Hits)
	}
}

// No matches is an answer, not a failure: rg and grep both exit 1 for it.
func TestScanNoMatchesIsNotAnError(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Scan(context.Background(), ScanSpec{Pattern: "nothing-matches-this", Dir: dir})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(res.Hits) != 0 || res.More {
		t.Errorf("result = %+v", res)
	}
}

// A glob narrows the search, which is what keeps a repo-wide pattern from walking
// files the caller never meant to search.
func TestScanHonoursGlob(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "keep.go"), []byte("needle\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "skip.txt"), []byte("needle\n"), 0o644)
	res, err := Scan(context.Background(), ScanSpec{Pattern: "needle", Glob: "*.go", Dir: dir, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != 1 || len(res.Hits) != 1 || !strings.HasSuffix(res.Hits[0].File, "keep.go") {
		t.Fatalf("result = %+v", res)
	}
}

func TestScanRequiresAPattern(t *testing.T) {
	if _, err := Scan(context.Background(), ScanSpec{Pattern: "  ", Dir: t.TempDir()}); err == nil {
		t.Error("an empty pattern should be refused")
	}
}

// A target that does not exist must say so. Both backends run with --no-messages
// (their warnings on a successful search would parse as matches), so without this
// check a bad path exits 2 with empty output and the model sees only "rg exited 2",
// which is indistinguishable from a crash and gets retried unchanged.
func TestScanNamesAMissingTarget(t *testing.T) {
	_, err := Scan(t.Context(), ScanSpec{Pattern: "package", Path: "no/such/file.go"})
	if err == nil {
		t.Fatal("scanning a missing path succeeded")
	}
	for _, want := range []string{"does not exist", "no/such/file.go", "omit it"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}
