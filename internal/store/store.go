// Package store manages pages: top-level folders inside a single directory.
//
// All file access goes through os.Root, so neither a crafted path nor a
// symbolic link can reach anything outside the page it belongs to.
package store

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// systemDir holds uploads in progress and, by default, the state file.
	// Its leading dot keeps it from ever being treated as a page.
	systemDir = ".shelf"
	indexFile = "index.html"

	maxNameLength = 100
)

var (
	ErrNotFound    = errors.New("not found")
	ErrExists      = errors.New("already exists")
	ErrInvalidName = errors.New("invalid page name")
	ErrInvalidPath = errors.New("invalid file path")
	ErrConflict    = errors.New("a file and a folder have the same path")
	ErrTooLarge    = errors.New("upload is too large")
	ErrEmpty       = errors.New("upload contains no files")
)

// Page describes one folder on the shelf.
type Page struct {
	Name     string    `json:"name"`
	Files    int       `json:"files"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	HasIndex bool      `json:"hasIndex"`
	Locked   bool      `json:"locked"`
}

// File describes one file inside a page. Path is relative to the page.
type File struct {
	Path     string    `json:"path"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
}

// Store reads and changes the pages directory.
type Store struct {
	root  *os.Root
	state *state
	mu    sync.Mutex // serializes everything that changes pages
}

// Open prepares the store. An empty dataDir keeps the state next to the pages.
func Open(pagesDir, dataDir string) (*Store, error) {
	if err := os.MkdirAll(pagesDir, 0o755); err != nil {
		return nil, fmt.Errorf("create pages directory: %w", err)
	}
	if dataDir == "" {
		dataDir = filepath.Join(pagesDir, systemDir)
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	st, err := loadState(filepath.Join(dataDir, "state.json"))
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(pagesDir)
	if err != nil {
		return nil, fmt.Errorf("open pages directory: %w", err)
	}
	s := &Store{root: root, state: st}
	s.removeLeftovers()
	return s, nil
}

// Close releases the pages directory.
func (s *Store) Close() error { return s.root.Close() }

// removeLeftovers deletes temporary folders of uploads interrupted by a restart.
func (s *Store) removeLeftovers() {
	entries, err := fs.ReadDir(s.root.FS(), systemDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "tmp-") {
			_ = s.root.RemoveAll(path.Join(systemDir, e.Name()))
		}
	}
}

// ValidName reports whether name can be used as a page name and URL segment.
func ValidName(name string) bool {
	if name == "" || name == "-" || strings.HasPrefix(name, ".") || !utf8.ValidString(name) {
		return false
	}
	if utf8.RuneCountInString(name) > maxNameLength || strings.TrimSpace(name) != name {
		return false
	}
	return !strings.ContainsFunc(name, func(r rune) bool {
		return r == '/' || r == '\\' || unicode.IsControl(r)
	})
}

// Hidden reports whether a path has a dot segment, such as .git or .env.
// Hidden files are never served; .well-known is the one exception.
func Hidden(rel string) bool {
	for seg := range strings.SplitSeq(rel, "/") {
		if strings.HasPrefix(seg, ".") && seg != "." && seg != ".well-known" {
			return true
		}
	}
	return false
}

// PageExists reports whether name is a page.
func (s *Store) PageExists(name string) bool {
	if !ValidName(name) {
		return false
	}
	info, err := s.root.Stat(name)
	return err == nil && info.IsDir()
}

// List returns every page, sorted by name.
func (s *Store) List() ([]Page, error) {
	entries, err := fs.ReadDir(s.root.FS(), ".")
	if err != nil {
		return nil, err
	}
	pages := []Page{}
	for _, e := range entries {
		if !s.PageExists(e.Name()) {
			continue
		}
		page, err := s.Page(e.Name())
		if err != nil {
			continue // removed while listing
		}
		pages = append(pages, page)
	}
	sort.Slice(pages, func(i, j int) bool {
		return strings.ToLower(pages[i].Name) < strings.ToLower(pages[j].Name)
	})
	return pages, nil
}

// Page returns the summary of a single page.
func (s *Store) Page(name string) (Page, error) {
	files, err := s.Files(name)
	if err != nil {
		return Page{}, err
	}
	p := Page{Name: name, Files: len(files), Locked: s.PasswordHash(name) != ""}
	for _, f := range files {
		p.Size += f.Size
		if f.Modified.After(p.Modified) {
			p.Modified = f.Modified
		}
		if f.Path == indexFile {
			p.HasIndex = true
		}
	}
	return p, nil
}

// Files lists all files of a page, sorted by path.
func (s *Store) Files(name string) ([]File, error) {
	page, err := s.openPage(name)
	if err != nil {
		return nil, err
	}
	defer page.Close()

	files := []File{}
	err = fs.WalkDir(page.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == "." {
				return err
			}
			return nil // unreadable or just removed: skip it, keep the rest
		}
		if d.IsDir() {
			return nil
		}
		info, err := page.Stat(p)
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		files = append(files, File{Path: p, Size: info.Size(), Modified: info.ModTime()})
		return nil
	})
	return files, err
}

// Has reports whether a page can answer a request for rel, either with a file
// or with a folder that has an index.html.
func (s *Store) Has(name, rel string) bool {
	f, _, err := s.OpenFile(name, rel)
	if errors.Is(err, ErrIsDir) {
		f, _, err = s.OpenFile(name, path.Join(rel, indexFile))
	}
	if err != nil {
		return false
	}
	f.Close()
	return true
}

// ErrIsDir is returned by OpenFile when the path is a folder.
var ErrIsDir = errors.New("is a folder")

// OpenFile opens a visible regular file of a page for serving.
func (s *Store) OpenFile(name, rel string) (*os.File, fs.FileInfo, error) {
	rel = path.Clean(strings.Trim(rel, "/"))
	if Hidden(rel) || !fs.ValidPath(rel) {
		return nil, nil, ErrNotFound
	}
	page, err := s.openPage(name)
	if err != nil {
		return nil, nil, err
	}
	defer page.Close()

	// Look before opening: opening a named pipe would block.
	info, err := page.Stat(rel)
	if err != nil {
		return nil, nil, ErrNotFound
	}
	if info.IsDir() {
		return nil, nil, ErrIsDir
	}
	if !info.Mode().IsRegular() {
		return nil, nil, ErrNotFound
	}
	f, err := page.Open(rel)
	if err != nil {
		return nil, nil, ErrNotFound
	}
	if info, err = f.Stat(); err != nil {
		f.Close()
		return nil, nil, ErrNotFound
	}
	return f, info, nil
}

func (s *Store) openPage(name string) (*os.Root, error) {
	if !s.PageExists(name) {
		return nil, ErrNotFound
	}
	page, err := s.root.OpenRoot(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	return page, err
}

// RenamePage renames a page and carries its password over.
func (s *Store) RenamePage(from, to string) error {
	if !ValidName(to) {
		return ErrInvalidName
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.PageExists(from) {
		return ErrNotFound
	}
	if from == to {
		return nil
	}
	if _, err := s.root.Lstat(to); err == nil {
		return ErrExists
	}
	// The new name is locked before the folder moves, so a crash in between
	// can never leave a protected page open.
	hash := s.PasswordHash(from)
	if err := s.state.setPassword(to, hash); err != nil {
		return err
	}
	if err := s.root.Rename(from, to); err != nil {
		_ = s.state.setPassword(to, "")
		return err
	}
	return s.state.setPassword(from, "")
}

// DeletePage removes a page with all its files and its password.
func (s *Store) DeletePage(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.PageExists(name) {
		return ErrNotFound
	}
	trash, err := s.tempDir()
	if err != nil {
		return err
	}
	defer s.root.RemoveAll(trash)
	if err := s.root.Rename(name, path.Join(trash, "page")); err != nil {
		return err
	}
	return s.state.setPassword(name, "")
}

// DeleteFile removes a file or a folder from a page.
func (s *Store) DeleteFile(name, rel string) error {
	rel, err := cleanPath(rel)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	page, err := s.openPage(name)
	if err != nil {
		return err
	}
	defer page.Close()
	if _, err := page.Lstat(rel); err != nil {
		return ErrNotFound
	}
	if err := page.RemoveAll(rel); err != nil {
		return err
	}
	pruneEmptyDirs(page, path.Dir(rel))
	return nil
}

// MoveFile renames a file or folder inside a page, creating folders as needed.
func (s *Store) MoveFile(name, from, to string) error {
	from, err := cleanPath(from)
	if err != nil {
		return err
	}
	if to, err = cleanPath(to); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	page, err := s.openPage(name)
	if err != nil {
		return err
	}
	defer page.Close()
	if _, err := page.Lstat(from); err != nil {
		return ErrNotFound
	}
	if from == to {
		return nil
	}
	if strings.HasPrefix(to, from+"/") {
		return ErrInvalidPath
	}
	if _, err := page.Lstat(to); err == nil {
		return ErrExists
	}
	if err := page.MkdirAll(path.Dir(to), 0o755); err != nil {
		return ErrConflict
	}
	if err := page.Rename(from, to); err != nil {
		return err
	}
	pruneEmptyDirs(page, path.Dir(from))
	return nil
}

// SetPassword protects a page. An empty password removes the protection.
func (s *Store) SetPassword(name, password string) error {
	hash := ""
	if password != "" {
		var err error
		if hash, err = HashPassword(password); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.PageExists(name) {
		return ErrNotFound
	}
	return s.state.setPassword(name, hash)
}

// PasswordHash returns the stored hash of a page, or "" if it is public.
func (s *Store) PasswordHash(name string) string { return s.state.password(name) }

// Secret returns the random key that signs sessions.
func (s *Store) Secret() []byte { return s.state.secret() }

// tempDir creates an empty folder on the same file system as the pages, so
// finished work can be moved into place with a single rename.
func (s *Store) tempDir() (string, error) {
	b := make([]byte, 8)
	rand.Read(b)
	dir := path.Join(systemDir, "tmp-"+hex.EncodeToString(b))
	return dir, s.root.MkdirAll(dir, 0o755)
}

// pruneEmptyDirs removes dir and its parents for as long as they are empty.
func pruneEmptyDirs(page *os.Root, dir string) {
	for dir != "." && page.Remove(dir) == nil {
		dir = path.Dir(dir)
	}
}

// cleanPath turns user input into a relative slash-separated path.
func cleanPath(p string) (string, error) {
	p = strings.ReplaceAll(p, "\\", "/")
	if strings.ContainsFunc(p, unicode.IsControl) || !utf8.ValidString(p) {
		return "", ErrInvalidPath
	}
	for seg := range strings.SplitSeq(p, "/") {
		if seg == ".." {
			return "", ErrInvalidPath
		}
	}
	p = strings.TrimPrefix(path.Clean("/"+p), "/")
	if p == "" || !fs.ValidPath(p) {
		return "", ErrInvalidPath
	}
	return p, nil
}
