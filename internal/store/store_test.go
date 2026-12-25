package store

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	hashIterations = 10 // keep the suite fast
	os.Exit(m.Run())
}

func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, dir
}

func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		full := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func upload(t *testing.T, s *Store, page string, mode Mode, dir string, files map[string]string) error {
	t.Helper()
	u, err := s.NewUpload(1 << 20)
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	for name, content := range files {
		if err := u.Add(name, strings.NewReader(content)); err != nil {
			return err
		}
	}
	return u.Commit(page, mode, dir)
}

func paths(t *testing.T, s *Store, page string) []string {
	t.Helper()
	files, err := s.Files(page)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range files {
		out = append(out, f.Path)
	}
	return out
}

func wantPaths(t *testing.T, s *Store, page string, want ...string) {
	t.Helper()
	if got := paths(t, s, page); !slices.Equal(got, want) {
		t.Errorf("files of %q = %q, want %q", page, got, want)
	}
}

func wantErr(t *testing.T, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Errorf("error = %v, want %v", got, want)
	}
}

func read(t *testing.T, s *Store, page, name string) string {
	t.Helper()
	f, _, err := s.OpenFile(page, name)
	if err != nil {
		t.Fatalf("open %s/%s: %v", page, name, err)
	}
	defer f.Close()
	raw, _ := io.ReadAll(f)
	return string(raw)
}

func TestValidName(t *testing.T) {
	for _, name := range []string{"a", "my-site", "v1.2", "Новый год", "a b", strings.Repeat("я", 100)} {
		if !ValidName(name) {
			t.Errorf("%q should be valid", name)
		}
	}
	for _, name := range []string{"", "-", ".", "..", ".git", "a/b", `a\b`, " a", "a\n", "\xff", strings.Repeat("a", 101)} {
		if ValidName(name) {
			t.Errorf("%q should be invalid", name)
		}
	}
}

func TestListIgnoresEverythingThatIsNotAPage(t *testing.T) {
	s, dir := newStore(t)
	write(t, dir, map[string]string{
		"b/index.html": "12345", "b/img/x.png": "123", "A/readme.txt": "1", "loose.html": "x", ".hidden/index.html": "x",
	})
	pages, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 2 || pages[0].Name != "A" || pages[1].Name != "b" {
		t.Fatalf("pages = %+v", pages)
	}
	if b := pages[1]; b.Files != 2 || b.Size != 8 || !b.HasIndex || b.Locked {
		t.Errorf("b = %+v", b)
	}
	if pages[0].HasIndex {
		t.Error("A has no index.html")
	}
}

func TestOpenFileStaysInsideThePage(t *testing.T) {
	s, dir := newStore(t)
	write(t, dir, map[string]string{
		"a/index.html": "a", "a/.env": "secret", "a/.git/config": "secret", "a/.well-known/x.json": "{}", "b/index.html": "b",
	})
	outside := filepath.Join(t.TempDir(), "outside.txt")
	os.WriteFile(outside, []byte("secret"), 0o644)
	os.Symlink(outside, filepath.Join(dir, "a", "absolute.txt"))
	os.Symlink("../b/index.html", filepath.Join(dir, "a", "sibling.html"))

	for _, name := range []string{"../b/index.html", ".env", ".git/config", "absolute.txt", "sibling.html", "missing", "a\x00b"} {
		if f, _, err := s.OpenFile("a", name); err == nil {
			f.Close()
			t.Errorf("%q must not be readable", name)
		}
	}
	if got := read(t, s, "a", ".well-known/x.json"); got != "{}" {
		t.Errorf(".well-known = %q", got)
	}
	_, _, err := s.OpenFile("a", "")
	wantErr(t, err, ErrIsDir)
}

func TestUploadModes(t *testing.T) {
	s, _ := newStore(t)
	files := map[string]string{"index.html": "one", "css/site.css": "one"}

	wantErr(t, upload(t, s, "a", Replace, "", files), ErrNotFound)
	wantErr(t, upload(t, s, "a", Merge, "", files), ErrNotFound)
	wantErr(t, upload(t, s, "a", Create, "", nil), ErrEmpty)
	wantErr(t, upload(t, s, "../a", Create, "", files), ErrInvalidName)
	wantErr(t, upload(t, s, "a", Create, "", files), nil)
	wantErr(t, upload(t, s, "a", Create, "", files), ErrExists)

	wantErr(t, upload(t, s, "a", Merge, "", map[string]string{"index.html": "two", "new.js": "two"}), nil)
	wantPaths(t, s, "a", "css/site.css", "index.html", "new.js")
	if got := read(t, s, "a", "index.html"); got != "two" {
		t.Errorf("index.html = %q", got)
	}
	wantErr(t, upload(t, s, "a", Merge, "/img/icons/", map[string]string{"x.svg": "x"}), nil)
	wantPaths(t, s, "a", "css/site.css", "img/icons/x.svg", "index.html", "new.js")

	if err := s.SetPassword("a", "pw"); err != nil {
		t.Fatal(err)
	}
	wantErr(t, upload(t, s, "a", Replace, "", map[string]string{"index.html": "three"}), nil)
	wantPaths(t, s, "a", "index.html")
	if s.PasswordHash("a") == "" {
		t.Error("replacing the files must keep the password")
	}
}

func TestMergeConflictChangesNothing(t *testing.T) {
	s, _ := newStore(t)
	wantErr(t, upload(t, s, "a", Create, "", map[string]string{"index.html": "one", "css/site.css": "one"}), nil)
	wantErr(t, upload(t, s, "a", Merge, "", map[string]string{"index.html": "two", "css": "file"}), ErrConflict)
	wantErr(t, upload(t, s, "a", Merge, "", map[string]string{"index.html/x": "two", "b.js": "two"}), ErrConflict)
	wantPaths(t, s, "a", "css/site.css", "index.html")
	if got := read(t, s, "a", "index.html"); got != "one" {
		t.Errorf("index.html = %q, want it untouched", got)
	}
}

func TestUploadRejectsUnsafePathsAndSizes(t *testing.T) {
	s, dir := newStore(t)
	for _, name := range []string{"../x", "a/../../x", `..\x`, "", "/", "a\x00"} {
		if err := upload(t, s, "a", Create, "", map[string]string{name: "x"}); err == nil {
			t.Errorf("path %q must be rejected", name)
		}
	}
	u, err := s.NewUpload(5)
	if err != nil {
		t.Fatal(err)
	}
	wantErr(t, u.Add("a", strings.NewReader("123")), nil)
	wantErr(t, u.Add("b", strings.NewReader("456")), ErrTooLarge)
	u.Close()

	left, _ := os.ReadDir(filepath.Join(dir, systemDir))
	if len(left) != 1 || left[0].Name() != "state.json" {
		t.Errorf("temporary files left behind: %v", left)
	}
}

func makeZip(t *testing.T, files map[string]string) io.Reader {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(w, content)
	}
	zw.Close()
	return &buf
}

func TestZip(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{"flat", map[string]string{"index.html": "x", "js/a.js": "x"}, []string{"index.html", "js/a.js"}},
		{"wrapped", map[string]string{"site/index.html": "x", "site/js/a.js": "x"}, []string{"index.html", "js/a.js"}},
		{"clutter", map[string]string{"site/index.html": "x", "__MACOSX/site/._index.html": "x", "site/.DS_Store": "x"}, []string{"index.html"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, _ := newStore(t)
			u, _ := s.NewUpload(1 << 20)
			defer u.Close()
			wantErr(t, u.AddZip(makeZip(t, tt.files)), nil)
			wantErr(t, u.Commit("a", Create, ""), nil)
			wantPaths(t, s, "a", tt.want...)
		})
	}

	s, _ := newStore(t)
	u, _ := s.NewUpload(100)
	defer u.Close()
	wantErr(t, u.AddZip(makeZip(t, map[string]string{"../evil": "x"})), ErrInvalidPath)
	wantErr(t, u.AddZip(strings.NewReader("not a zip")), ErrInvalidPath)
	wantErr(t, u.AddZip(makeZip(t, map[string]string{"bomb": strings.Repeat("0", 1000)})), ErrTooLarge)
}

func TestRenameAndDeletePage(t *testing.T) {
	s, dir := newStore(t)
	write(t, dir, map[string]string{"a/index.html": "a", "b/index.html": "b"})
	if err := s.SetPassword("a", "pw"); err != nil {
		t.Fatal(err)
	}
	hash := s.PasswordHash("a")

	wantErr(t, s.RenamePage("a", "b"), ErrExists)
	wantErr(t, s.RenamePage("a", "x/y"), ErrInvalidName)
	wantErr(t, s.RenamePage("nope", "c"), ErrNotFound)
	if s.PasswordHash("a") != hash || s.PasswordHash("b") != "" {
		t.Error("failed renames must not touch passwords")
	}
	wantErr(t, s.RenamePage("a", "c"), nil)
	if s.PageExists("a") || s.PasswordHash("a") != "" || s.PasswordHash("c") != hash {
		t.Error("the password must move with the page")
	}
	wantErr(t, s.DeletePage("c"), nil)
	if s.PageExists("c") || s.PasswordHash("c") != "" {
		t.Error("deleting a page must delete its password")
	}
	wantErr(t, s.DeletePage(".shelf"), ErrNotFound)
}

func TestMoveAndDeleteFiles(t *testing.T) {
	s, dir := newStore(t)
	write(t, dir, map[string]string{"a/index.html": "x", "a/old/deep/x.js": "x", "b/index.html": "b"})

	wantErr(t, s.MoveFile("a", "old/deep/x.js", "js/x.js"), nil)
	wantPaths(t, s, "a", "index.html", "js/x.js")
	if _, err := os.Stat(filepath.Join(dir, "a", "old")); !os.IsNotExist(err) {
		t.Error("empty folders should disappear")
	}
	wantErr(t, s.MoveFile("a", "js/x.js", "index.html"), ErrExists)
	wantErr(t, s.MoveFile("a", "js/x.js", "../b/x.js"), ErrInvalidPath)
	wantErr(t, s.MoveFile("a", "js", "js/js"), ErrInvalidPath)
	wantErr(t, s.MoveFile("a", "js/x.js", "index.html/x.js"), ErrConflict)
	wantErr(t, s.MoveFile("a", "nope", "x"), ErrNotFound)

	wantErr(t, s.DeleteFile("a", "../b/index.html"), ErrInvalidPath)
	wantErr(t, s.DeleteFile("a", "/"), ErrInvalidPath)
	wantErr(t, s.DeleteFile("a", "nope"), ErrNotFound)
	wantErr(t, s.DeleteFile("a", "js/x.js"), nil)
	wantPaths(t, s, "a", "index.html")
}

func TestStateSurvivesRestart(t *testing.T) {
	s, dir := newStore(t)
	write(t, dir, map[string]string{"a/index.html": "a"})
	if err := s.SetPassword("a", "pw"); err != nil {
		t.Fatal(err)
	}
	again, err := Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if !CheckPassword(again.PasswordHash("a"), "pw") || !bytes.Equal(again.Secret(), s.Secret()) {
		t.Error("state was not restored")
	}

	os.WriteFile(filepath.Join(dir, systemDir, "state.json"), []byte("{"), 0o600)
	if _, err := Open(dir, ""); err == nil {
		t.Error("a damaged state file must stop the start, not unlock every page")
	}
}

func TestPasswords(t *testing.T) {
	hash, err := HashPassword("пароль")
	if err != nil {
		t.Fatal(err)
	}
	if !CheckPassword(hash, "пароль") || CheckPassword(hash, "Пароль") || CheckPassword("", "") || CheckPassword("a$b$c$d", "") {
		t.Error("password check is wrong")
	}
	if other, _ := HashPassword("пароль"); other == hash {
		t.Error("hashes must be salted")
	}
}
