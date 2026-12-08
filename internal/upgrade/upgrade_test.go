package upgrade

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A tag has three numeric parts and an optional suffix. The suffix sorts before
// the release it leads to, which is what "prerelease" means: v0.9.8-rc1 is older
// than v0.9.8, so an rc install can be upgraded by the final tag.
func TestParseVersionAndOrdering(t *testing.T) {
	cases := []struct {
		a, b  string
		aLess bool
	}{
		{"v0.9.7", "v0.9.8", true},
		{"v0.9.8", "v0.9.7", false},
		{"v0.9.8", "v0.9.8", false},
		{"0.9.8", "v0.9.8", false},      // the v is optional
		{"v0.9", "v0.9.1", true},        // missing parts are zero
		{"v0.9.8-rc1", "v0.9.8", true},  // a prerelease is older
		{"v0.9.8", "v0.9.8-rc1", false}, // and the release is newer
		{"v0.10.0", "v0.9.99", false},   // parts compare as numbers, not strings
	}
	for _, c := range cases {
		a, err := ParseVersion(c.a)
		if err != nil {
			t.Fatalf("ParseVersion(%q): %v", c.a, err)
		}
		b, err := ParseVersion(c.b)
		if err != nil {
			t.Fatalf("ParseVersion(%q): %v", c.b, err)
		}
		if got := a.Less(b); got != c.aLess {
			t.Errorf("(%s).Less(%s) = %v, want %v", c.a, c.b, got, c.aLess)
		}
	}

	for _, bad := range []string{"", "v", "vx.y.z", "v1.2.3.4"} {
		if _, err := ParseVersion(bad); err == nil {
			t.Errorf("ParseVersion(%q) should fail", bad)
		}
	}
}

// checksums.txt is `sha256sum ./*` output, so paths carry a "./" prefix; a
// lookup that forgot it would find nothing and every upgrade would fail.
func TestChecksumForAcceptsBothForms(t *testing.T) {
	const sums = "aaa111  ./pai_0.9.8_darwin_arm64\nbbb222  ./checksums.txt\n"
	got, err := checksumFor(sums, "pai_0.9.8_darwin_arm64")
	if err != nil || got != "aaa111" {
		t.Fatalf("= (%q, %v), want aaa111", got, err)
	}
	if _, err := checksumFor(sums, "pai_0.9.8_linux_amd64"); err == nil {
		t.Fatal("a missing entry should be an error, not an empty match")
	}
	// A line with one field or three is not a checksum line.
	if _, err := checksumFor("junk\n", "pai_0.9.8_darwin_arm64"); err == nil {
		t.Fatal("malformed input should error")
	}
}

// Asset names must match the release layout exactly; a typo here is a 404 at
// upgrade time, after the user has committed to the command.
func TestAssetNaming(t *testing.T) {
	cases := []struct {
		p    Platform
		tag  string
		want string
	}{
		{Platform{OS: "darwin", Arch: "arm64"}, "v0.9.8", "pai_0.9.8_darwin_arm64"},
		{Platform{OS: "linux", Arch: "amd64"}, "v0.9.8", "pai_0.9.8_linux_amd64"},
		{Platform{OS: "windows", Arch: "amd64", Ext: ".exe"}, "v0.9.8", "pai_0.9.8_windows_amd64.exe"},
	}
	for _, c := range cases {
		if got := c.p.Asset(c.tag); got != c.want {
			t.Errorf("Asset(%q) = %q, want %q", c.tag, got, c.want)
		}
	}
}

// Current must accept the platform it is compiled for, or refuse clearly: an
// install on an unpublished target has no binary to download.
func TestCurrentAcceptsThisPlatform(t *testing.T) {
	p, err := Current()
	if err != nil {
		if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
			t.Fatalf("this is a published target: %v", err)
		}
		t.Skipf("no prebuilt binary for %s/%s: %v", runtime.GOOS, runtime.GOARCH, err)
	}
	if p.OS != runtime.GOOS || p.Arch != runtime.GOARCH {
		t.Fatalf("Current = %+v, want this platform", p)
	}
}

// The safety property the whole package exists for: when the new binary cannot
// run, the installed one must be exactly as it was.
func TestInstallLeavesTheOriginalWhenVerificationFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pai")
	original := []byte("#!/bin/sh\necho 'PAI version: v0.9.7'\n")
	if err := os.WriteFile(path, original, 0o755); err != nil {
		t.Fatal(err)
	}

	// Not a program: VerifyRuns fails and nothing is renamed into place.
	bad := []byte("this is not an executable\n")
	err := Install(context.Background(), path, Platform{}, bad, "v0.9.8")
	if err == nil {
		t.Fatal("installing a non-executable succeeded")
	}
	got, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(got) != string(original) {
		t.Fatalf("the installed binary changed despite a failed verification:\n%s", got)
	}
	if info, _ := os.Stat(path); info.Mode().Perm()&0o111 == 0 {
		t.Fatal("the original lost its executable bit")
	}
}

// And on success it replaces the file with one that reports the requested
// version, keeping the original mode.
func TestInstallReplacesWhenTheNewBinaryRuns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake binary is a shell script")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "pai")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho 'PAI version: v0.9.7'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	fresh := []byte("#!/bin/sh\necho 'PAI version: v0.9.8'\n")
	if err := Install(context.Background(), path, Platform{}, fresh, "v0.9.8"); err != nil {
		t.Fatalf("Install: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(fresh) {
		t.Fatalf("the file was not replaced:\n%s", got)
	}
	// No temporary file may be left beside it.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "pai" {
			t.Errorf("left a stray file: %s", e.Name())
		}
	}
}

// VerifyRuns must reject a binary that runs but reports the wrong version: that
// is what an asset naming mistake or a stale mirror looks like.
func TestVerifyRunsChecksTheReportedVersion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake binary is a shell script")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "pai")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho 'PAI version: v0.9.7'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := VerifyRuns(path, "v0.9.8"); err == nil {
		t.Fatal("a binary reporting the wrong version passed verification")
	}
	if err := VerifyRuns(path, "v0.9.7"); err != nil {
		t.Fatalf("the right version was rejected: %v", err)
	}
}
