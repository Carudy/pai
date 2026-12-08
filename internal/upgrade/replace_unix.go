//go:build !windows

package upgrade

import "os"

// replace swaps the new binary into place on a Unix filesystem. A rename over an
// existing path is atomic, and any process already running the old binary keeps
// its own inode, so an in-flight `pai serve` is unaffected.
//
// Writing a new inode instead of overwriting the old one also avoids inheriting
// macOS's com.apple.quarantine attribute: a binary carrying it is SIGKILLed on
// launch (exit 137) even though its ad-hoc signature still verifies.
func replace(path, newPath string) error {
	return os.Rename(newPath, path)
}
