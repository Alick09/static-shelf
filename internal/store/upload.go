package store

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
)

const maxUploadFiles = 20_000

// Mode decides what happens to a page when an upload is committed.
type Mode string

const (
	Create  Mode = "create"  // the page must not exist yet
	Replace Mode = "replace" // swap the whole content of an existing page
	Merge   Mode = "merge"   // add files to an existing page, overwriting
)

// Upload collects files in a temporary folder. Nothing is visible to visitors
// until Commit, and a failed upload leaves the page untouched.
type Upload struct {
	store *Store
	dir   string // temporary folder, relative to the pages directory
	root  *os.Root
	left  int64 // bytes that may still be written
	files map[string]bool
	zip   bool
}

// NewUpload starts an upload limited to maxBytes of unpacked content.
func (s *Store) NewUpload(maxBytes int64) (*Upload, error) {
	dir, err := s.tempDir()
	if err != nil {
		return nil, err
	}
	if err := s.root.Mkdir(path.Join(dir, "files"), 0o755); err != nil {
		return nil, err
	}
	root, err := s.root.OpenRoot(path.Join(dir, "files"))
	if err != nil {
		return nil, err
	}
	return &Upload{store: s, dir: dir, root: root, left: maxBytes, files: map[string]bool{}}, nil
}

// Close discards whatever has not been committed.
func (u *Upload) Close() {
	u.root.Close()
	_ = u.store.root.RemoveAll(u.dir)
}

// Add stores one file. Operating system clutter is skipped silently.
func (u *Upload) Add(name string, r io.Reader) error {
	name, err := cleanPath(name)
	if err != nil {
		return err
	}
	if isClutter(name) {
		_, err := io.Copy(io.Discard, r)
		return err
	}
	if len(u.files) >= maxUploadFiles {
		return ErrTooLarge
	}
	if err := u.root.MkdirAll(path.Dir(name), 0o755); err != nil {
		return ErrConflict
	}
	f, err := u.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return ErrConflict
	}
	n, err := io.Copy(f, io.LimitReader(r, u.left+1))
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if n > u.left {
		return ErrTooLarge
	}
	u.left -= n
	u.files[name] = true
	return nil
}

// AddZip unpacks an archive. Links and other special entries are ignored.
func (u *Upload) AddZip(r io.Reader) error {
	archive, err := u.store.root.OpenFile(path.Join(u.dir, "archive.zip"), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer archive.Close()
	size, err := io.Copy(archive, r)
	if err != nil {
		return err
	}
	zr, err := zip.NewReader(archive, size)
	if err != nil {
		return fmt.Errorf("%w: not a valid ZIP archive", ErrInvalidPath)
	}
	u.zip = true
	for _, entry := range zr.File {
		if !entry.Mode().IsRegular() || strings.HasSuffix(entry.Name, "/") {
			continue
		}
		rc, err := entry.Open()
		if err != nil {
			return fmt.Errorf("%w: cannot unpack %q", ErrInvalidPath, entry.Name)
		}
		err = u.Add(entry.Name, rc)
		rc.Close()
		if errors.Is(err, zip.ErrChecksum) || errors.Is(err, io.ErrUnexpectedEOF) {
			return fmt.Errorf("%w: cannot unpack %q", ErrInvalidPath, entry.Name)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Commit publishes the upload as page name. For Merge, dir is the folder
// inside the page that receives the files; it is ignored otherwise.
func (u *Upload) Commit(name string, mode Mode, dir string) error {
	if !ValidName(name) {
		return ErrInvalidName
	}
	if len(u.files) == 0 {
		return ErrEmpty
	}
	u.store.mu.Lock()
	defer u.store.mu.Unlock()
	switch mode {
	case Create:
		if _, err := u.store.root.Lstat(name); err == nil {
			return ErrExists
		}
		return u.store.root.Rename(u.contentDir(), name)
	case Replace:
		return u.replace(name)
	case Merge:
		return u.merge(name, dir)
	}
	return fmt.Errorf("unknown upload mode %q", mode)
}

func (u *Upload) replace(name string) error {
	root := u.store.root
	if !u.store.PageExists(name) {
		return ErrNotFound
	}
	old := path.Join(u.dir, "old")
	if err := root.Rename(name, old); err != nil {
		return err
	}
	if err := root.Rename(u.contentDir(), name); err != nil {
		return errors.Join(err, root.Rename(old, name))
	}
	return nil
}

func (u *Upload) merge(name, dir string) error {
	if strings.Trim(dir, "/ ") == "" {
		dir = "."
	} else {
		var err error
		if dir, err = cleanPath(dir); err != nil {
			return err
		}
	}
	page, err := u.store.openPage(name)
	if err != nil {
		return err
	}
	defer page.Close()

	// Check everything first, so a conflict does not leave half an update.
	for file := range u.files {
		target := path.Join(dir, file)
		if info, err := page.Lstat(target); err == nil && info.IsDir() {
			return fmt.Errorf("%w: %s", ErrConflict, target)
		}
		for parent := path.Dir(target); parent != "."; parent = path.Dir(parent) {
			if info, err := page.Stat(parent); err == nil && !info.IsDir() {
				return fmt.Errorf("%w: %s", ErrConflict, parent)
			}
		}
	}
	for file := range u.files {
		target := path.Join(dir, file)
		if err := page.MkdirAll(path.Dir(target), 0o755); err != nil {
			return err
		}
		if err := u.store.root.Rename(path.Join(u.dir, "files", file), path.Join(name, target)); err != nil {
			return err
		}
	}
	return nil
}

// contentDir returns the folder that becomes the page. Archives usually wrap
// everything in one folder; that wrapper is not part of the page.
func (u *Upload) contentDir() string {
	base := path.Join(u.dir, "files")
	if !u.zip {
		return base
	}
	entries, err := fs.ReadDir(u.root.FS(), ".")
	if err == nil && len(entries) == 1 && entries[0].IsDir() {
		return path.Join(base, entries[0].Name())
	}
	return base
}

func isClutter(name string) bool {
	if strings.HasPrefix(name, "__MACOSX/") {
		return true
	}
	base := path.Base(name)
	switch base {
	case ".DS_Store", "Thumbs.db", "desktop.ini":
		return true
	}
	return strings.HasPrefix(base, "._")
}
