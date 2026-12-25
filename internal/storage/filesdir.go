package storage

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// RequireFilesDir returns the pinned absolute root after checking its nearest
// existing ancestor. It never creates a missing tree or falls back to cwd/temp.
// The small private probe checks OS permissions (including ACLs); useful I/O
// must still handle errors because permissions can change after this check.
func (db *DB) RequireFilesDir() (string, error) {
	db.filesDirMu.RLock()
	root, home := db.filesDir, db.filesHome
	db.filesDirMu.RUnlock()
	fail := func(err error) (string, error) {
		return "", fmt.Errorf("storage: durable files directory unavailable; set %s to an absolute persistent path: %w", filesDirEnv, err)
	}
	if root == "" || !filepath.IsAbs(root) {
		return fail(fmt.Errorf("files root must be a nonempty absolute path"))
	}
	if home != "" {
		info, err := os.Stat(home)
		if err != nil {
			return fail(err)
		}
		if !info.IsDir() {
			return fail(fmt.Errorf("home %q is not a directory", home))
		}
	}
	root = filepath.Clean(root)
	ancestor := root
	for {
		info, err := os.Stat(ancestor)
		if err == nil {
			if !info.IsDir() {
				return fail(fmt.Errorf("%q is not a directory", ancestor))
			}
			break
		}
		if !os.IsNotExist(err) {
			return fail(err)
		}
		// A dangling symlink is an unavailable configured root, not a missing
		// directory that can safely be created beneath a usable ancestor.
		if _, linkErr := os.Lstat(ancestor); linkErr == nil {
			return fail(err)
		} else if !os.IsNotExist(linkErr) {
			return fail(linkErr)
		}
		parent := filepath.Dir(ancestor)
		if parent == ancestor {
			return fail(err)
		}
		ancestor = parent
	}
	// Opening and reading the directory detects unreadable roots before a
	// metadata DELETE, while creating a unique probe checks write/search access.
	dir, err := os.Open(ancestor)
	if err != nil {
		return fail(err)
	}
	_, readErr := dir.Readdirnames(1)
	closeErr := dir.Close()
	if readErr != nil && readErr != io.EOF {
		return fail(readErr)
	}
	if closeErr != nil {
		return fail(closeErr)
	}
	probe, err := os.CreateTemp(ancestor, ".onebase-files-check-*")
	if err != nil {
		return fail(err)
	}
	closeErr = probe.Close()
	removeErr := os.Remove(probe.Name())
	if closeErr != nil {
		return fail(closeErr)
	}
	if removeErr != nil {
		return fail(removeErr)
	}
	return root, nil
}

// A writable parent suffices for a new upload but cannot establish that the
// storage volume containing an existing object is mounted.
func (db *DB) existingFilesDir() (string, error) {
	root, err := db.RequireFilesDir()
	if err != nil {
		return "", err
	}
	if _, err = os.Stat(root); err != nil {
		return "", fmt.Errorf("storage: check %s before deleting disk metadata: %w", filesDirEnv, err)
	}
	return root, nil
}
