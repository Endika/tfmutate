package adapters

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// link is the hardlink primitive; a variable so tests can simulate filesystems
// that refuse links.
var link = os.Link

// linkFallback reports whether a failed hardlink should degrade to a copy:
// cross-device, not permitted, too many links or unsupported by the filesystem.
func linkFallback(err error) bool {
	for _, errno := range []error{syscall.EXDEV, syscall.EPERM, syscall.EMLINK, syscall.ENOTSUP} {
		if errors.Is(err, errno) {
			return true
		}
	}
	return false
}

// linkTree recreates the template tree at dst. Directories are created,
// symlinks are recreated, files under .terraform/ (large provider binaries,
// never written by tests) are hardlinked with a copy fallback when the
// filesystem refuses links, and every other file is really copied so mutating
// a worker never touches the template or another worker.
func linkTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(target, info.Mode().Perm()|0o700)
		case info.Mode()&fs.ModeSymlink != 0:
			dest, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(dest, target)
		case inDotTerraform(rel):
			// Invariant: workers never write under .terraform/ (only the template's
			// init does); otherwise a write would corrupt every worker at once.
			err := link(path, target)
			if linkFallback(err) {
				return copyFile(path, target, info.Mode().Perm())
			}
			return err
		default:
			return copyFile(path, target, info.Mode().Perm())
		}
	})
}

// inDotTerraform reports whether the relative path lies under a .terraform dir.
func inDotTerraform(rel string) bool {
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if part == ".terraform" {
			return true
		}
	}
	return false
}
