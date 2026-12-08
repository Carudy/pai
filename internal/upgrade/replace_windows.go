//go:build windows

package upgrade

import (
	"fmt"
	"os"
)

// replace swaps the new binary into place on Windows, where a running executable
// cannot be overwritten or renamed over: the file is locked by the image section
// the process runs from.
//
// The order is therefore: move the current binary aside, put the new one in its
// place, then try to delete the old one. That last step fails while this process
// is the one running from it, so the leftover is removed on the next start.
func replace(path, newPath string) error {
	old := path + ".old"
	// A leftover from a previous upgrade can be removed now: nothing runs from it.
	_ = os.Remove(old)
	if err := os.Rename(path, old); err != nil {
		return fmt.Errorf("move the current binary aside: %w", err)
	}
	if err := os.Rename(newPath, path); err != nil {
		// Put the original back; a half-upgraded install is worse than an old one.
		_ = os.Rename(old, path)
		return fmt.Errorf("install the new binary: %w", err)
	}
	// Expected to fail: this process still holds the old image open.
	_ = os.Remove(old)
	return nil
}
