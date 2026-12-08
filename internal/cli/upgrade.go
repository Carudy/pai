package cli

// `pai upgrade` replaces the installed binary with a newer GitHub release.
//
// It exists because the install path is a URL a user has to remember and adapt:
// which platform, which directory, whether to verify. The command knows its own
// platform and its own path, verifies the download against the release's
// checksums.txt, runs it once to prove it starts, and only then renames it into
// place — so a failed upgrade always leaves a working binary behind.

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Carudy/pai/internal/core"
	"github.com/Carudy/pai/internal/tui"
	"github.com/Carudy/pai/internal/upgrade"
)

func upgradeHelp() string {
	return `FLAGS
  --check           report the newest release without changing anything
  --version <tag>   install a specific tag instead of the newest (a rollback)
  --force           reinstall even when the newest release is not newer

Replaces the running binary in place. The download is verified against the
release's checksums.txt and executed once before it replaces anything, so a
failed upgrade leaves the installed binary untouched.

A running "pai serve" keeps working: it holds the old file open, and the new
version applies to the next process started from that path.`
}

func runUpgrade(ctx context.Context, args []string, stdout io.Writer, log *tui.Logger) int {
	var check, force bool
	var target string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--check", "-c":
			check = true
		case "--force", "-f":
			force = true
		case "--version", "-v":
			if i+1 >= len(args) {
				log.Errorf("Usage: pai upgrade --version <tag>\n")
				return 1
			}
			i++
			target = args[i]
		case "-h", "--help":
			fmt.Fprintln(stdout, upgradeHelp())
			return 0
		default:
			log.Errorf("Unknown flag %q for upgrade; try --check, --version <tag>, or --force\n", args[i])
			return 1
		}
	}

	platform, err := upgrade.Current()
	if err != nil {
		log.Errorf("Error: %v\n", err)
		return 1
	}

	client := upgrade.NewClient()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	if target == "" {
		latest, err := upgrade.LatestTag(ctx, client)
		if err != nil {
			log.Errorf("Error: %v\n", err)
			return 1
		}
		target = latest
	}

	current, currentErr := upgrade.ParseVersion(core.Version)
	wanted, wantErr := upgrade.ParseVersion(target)
	if currentErr != nil || wantErr != nil {
		// A development build reports a version that does not parse; refuse to
		// guess whether it is newer.
		if !force {
			log.Errorf("This binary reports %q, which is not a release version.\nRe-run with --force to install %s anyway.\n", core.Version, target)
			return 1
		}
	}

	if !force && currentErr == nil && wantErr == nil && !current.Less(wanted) {
		fmt.Fprintf(stdout, "pai %s is up to date (newest release: %s)\n", core.Version, target)
		return 0
	}

	if check {
		fmt.Fprintf(stdout, "pai %s → %s available (%s/%s)\n", core.Version, target, platform.OS, platform.Arch)
		return 0
	}

	self, err := os.Executable()
	if err != nil {
		log.Errorf("Error: cannot find the running binary: %v\n", err)
		return 1
	}
	// The path the user invokes, not a temp copy of it, is what gets replaced.
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		self = resolved
	}

	fmt.Fprintf(stdout, "Downloading pai %s (%s/%s)…\n", target, platform.OS, platform.Arch)
	data, err := upgrade.Download(ctx, client, target, platform)
	if err != nil {
		log.Errorf("Error: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Verified sha256 (%d bytes)\n", len(data))

	// The version the binary will report, which is the tag it was built from.
	stamp := target
	if !strings.HasPrefix(stamp, "v") {
		stamp = "v" + stamp
	}
	if err := upgrade.Install(ctx, self, platform, data, stamp); err != nil {
		log.Errorf("Error: %v\nThe installed binary was not changed.\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Installed %s to %s\n", stamp, self)
	if currentErr == nil && wantErr == nil && wanted.Less(current) {
		fmt.Fprintf(stdout, "Note: this is a downgrade from %s; re-run `pai upgrade` to return to the newest release.\n", core.Version)
	}
	return 0
}
