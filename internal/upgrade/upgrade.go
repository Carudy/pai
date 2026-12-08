// Package upgrade replaces the running binary with a newer GitHub release.
//
// It talks to the release pages directly rather than the API: /releases/latest
// redirects to /releases/tag/<version>, whose last path element is the tag. That
// keeps the command working without a token and without hitting the
// unauthenticated rate limit, and it is the same route install.sh takes.
//
// The rule the whole package is built around: a failed upgrade must leave a
// working binary behind. Everything is downloaded, checksummed, and executed from
// a temporary directory first, so by the time anything touches the installed path
// the replacement is known to be intact and runnable.
package upgrade

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	repo     = "Carudy/pai"
	releases = "https://github.com/" + repo + "/releases"
	// maxBinary bounds a download. The released binaries are ~15 MB; this leaves
	// room to grow while refusing to fill a disk from a wrong URL.
	maxBinary = 256 << 20
)

// Version is a release tag split into comparable parts. A tag with a suffix
// (v1.0.0-rc1) sorts before the plain release, which is what "prerelease" means.
type Version struct {
	Parts [3]int
	Pre   string
}

// ParseVersion accepts "v0.9.8", "0.9.8", "v0.9" and "v0.9.8-rc1".
func ParseVersion(s string) (Version, error) {
	var v Version
	s = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), "v"))
	if s == "" {
		return v, errors.New("empty version")
	}
	core, pre, _ := strings.Cut(s, "-")
	v.Pre = pre
	fields := strings.Split(core, ".")
	if len(fields) > 3 {
		return v, fmt.Errorf("version %q has more than three parts", s)
	}
	for i, f := range fields {
		n, err := strconv.Atoi(f)
		if err != nil {
			return v, fmt.Errorf("version %q is not numeric", s)
		}
		v.Parts[i] = n
	}
	return v, nil
}

// Less reports whether v is older than o.
func (v Version) Less(o Version) bool {
	for i := range v.Parts {
		if v.Parts[i] != o.Parts[i] {
			return v.Parts[i] < o.Parts[i]
		}
	}
	// Equal numbers: a prerelease sorts before the release it leads to.
	return v.Pre != "" && o.Pre == ""
}

func (v Version) String() string {
	s := fmt.Sprintf("v%d.%d.%d", v.Parts[0], v.Parts[1], v.Parts[2])
	if v.Pre != "" {
		s += "-" + v.Pre
	}
	return s
}

// Platform is a published build target.
type Platform struct {
	OS   string
	Arch string
	Ext  string
}

// Current reports the target this binary was built for, or an error when no
// prebuilt asset exists for it (the release publishes three).
func Current() (Platform, error) {
	p := Platform{OS: runtime.GOOS, Arch: runtime.GOARCH}
	switch p.OS + "/" + p.Arch {
	case "linux/amd64", "darwin/arm64", "windows/amd64":
	default:
		return Platform{}, fmt.Errorf("no prebuilt binary for %s/%s; build from source: go install github.com/%s/cmd/pai@latest", p.OS, p.Arch, repo)
	}
	if p.OS == "windows" {
		p.Ext = ".exe"
	}
	return p, nil
}

// Asset names the versioned file for this platform, matching the release layout
// pai_<version>_<os>_<arch>[.exe].
func (p Platform) Asset(version string) string {
	return fmt.Sprintf("pai_%s_%s_%s%s", strings.TrimPrefix(version, "v"), p.OS, p.Arch, p.Ext)
}

// LatestTag resolves the newest release tag without the API.
func LatestTag(ctx context.Context, c *http.Client) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, releases+"/latest", nil)
	if err != nil {
		return "", err
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", fmt.Errorf("reach github.com: %w", err)
	}
	defer resp.Body.Close()
	// Draining is unnecessary for a redirect chain, but an unexpected body must
	// not be left dangling.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("look up the latest release: HTTP %d", resp.StatusCode)
	}
	// The redirect chain ends at .../releases/tag/<version>.
	if u := resp.Request.URL; u != nil {
		if i := strings.LastIndex(u.Path, "/tag/"); i >= 0 {
			if tag := strings.Trim(u.Path[i+len("/tag/"):], "/"); tag != "" {
				return tag, nil
			}
		}
	}
	return "", errors.New("could not read a version from the release redirect; pass --version to pin one")
}

// Download fetches one release asset and checks it against the release's
// checksums.txt. A tag that does not exist, or a truncated download, fails here
// rather than after the installed binary is gone.
func Download(ctx context.Context, c *http.Client, tag string, p Platform) ([]byte, error) {
	base := fmt.Sprintf("%s/download/%s", releases, tag)
	asset := p.Asset(tag)
	body, err := fetch(ctx, c, base+"/"+asset)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", asset, err)
	}
	sums, err := fetch(ctx, c, base+"/checksums.txt")
	if err != nil {
		return nil, fmt.Errorf("download checksums.txt: %w", err)
	}
	want, err := checksumFor(string(sums), asset)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(body)
	if got := hex.EncodeToString(sum[:]); got != want {
		return nil, fmt.Errorf("checksum mismatch for %s: got %s, want %s (the download may be corrupt)", asset, got, want)
	}
	return body, nil
}

func fetch(ctx context.Context, c *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBinary))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, errors.New("the server returned an empty body")
	}
	return data, nil
}

// checksumFor picks one file's hash from a `sha256sum ./*` listing, whose paths
// carry a "./" prefix.
func checksumFor(checksums, asset string) (string, error) {
	for _, line := range strings.Split(checksums, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) != 2 {
			continue
		}
		if strings.TrimPrefix(fields[1], "./") == asset {
			return fields[0], nil
		}
	}
	return "", fmt.Errorf("no checksum entry for %s in checksums.txt", asset)
}

// NewClient is the client every command uses: bounded, and following redirects
// because the release download and the latest-tag lookup both rely on them.
func NewClient() *http.Client {
	return &http.Client{Timeout: 5 * time.Minute}
}

// VerifyRuns executes a downloaded binary with -v. It catches the failures a
// checksum cannot: a build for another architecture, or an archive that is valid
// but not the program we think it is. The file is left untouched on failure.
func VerifyRuns(path, expect string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "-v").CombinedOutput()
	if err != nil {
		return fmt.Errorf("the downloaded binary does not run: %w: %s", err, firstLine(string(out)))
	}
	if !strings.Contains(string(out), expect) {
		return fmt.Errorf("the downloaded binary reports %q, not %q", firstLine(string(out)), expect)
	}
	return nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 160 {
		s = s[:160] + "…"
	}
	return s
}

// Install writes data over path atomically: a new file in the same directory, then
// a rename, so a failure part-way leaves the old binary intact and executable.
func Install(ctx context.Context, path string, p Platform, data []byte, version string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("inspect %s: %w", path, err)
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".pai-upgrade-*"+p.Ext)
	if err != nil {
		return fmt.Errorf("write beside %s: %w (is the directory writable? it may need a reinstall via install.sh with PAI_INSTALL_DIR)", path, err)
	}
	name := tmp.Name()
	defer os.Remove(name) // no-op once the rename below succeeds
	// The released binary is executable already; the mode comes from the old file
	// so an unusual umask cannot make the replacement unrunnable.
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write %s: %w", name, err)
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, info.Mode().Perm()|0o111); err != nil {
		return fmt.Errorf("chmod %s: %w", name, err)
	}
	if err := VerifyRuns(name, version); err != nil {
		return err
	}
	if err := replace(path, name); err != nil {
		return err
	}
	return nil
}
