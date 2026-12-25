package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Alick09/static-shelf/internal/store"
)

const master = "correct horse"

type client struct {
	t   *testing.T
	url string
	*http.Client
}

// newClient starts a server on a directory with the given files.
func newClient(t *testing.T, files map[string]string) *client {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		full := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	st, err := store.Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(st, Config{MasterPassword: master, MaxUpload: 1 << 20}))
	t.Cleanup(func() { srv.Close(); st.Close() })
	return (&client{t: t, url: srv.URL}).fresh()
}

// fresh returns a visitor without cookies on the same server.
func (c *client) fresh() *client {
	jar, _ := cookiejar.New(nil)
	return &client{t: c.t, url: c.url, Client: &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

type response struct {
	status   int
	location string
	body     string
	header   http.Header
}

func (c *client) do(method, path, body string, headers ...string) response {
	c.t.Helper()
	req, err := http.NewRequest(method, c.url+path, strings.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := c.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return response{resp.StatusCode, resp.Header.Get("Location"), string(raw), resp.Header}
}

// from requests path the way a browser does while showing the page at referer.
func (c *client) from(referer, path string) response {
	return c.do("GET", path, "", "Referer", c.url+referer)
}

func (c *client) login() *client {
	c.t.Helper()
	if r := c.do("POST", "/-/api/login", `{"password":"`+master+`"}`); r.status != 204 {
		c.t.Fatalf("login: %d %s", r.status, r.body)
	}
	return c
}

func (c *client) unlock(page, password, next string) response {
	form := url.Values{"page": {page}, "password": {password}, "next": {next}}
	return c.do("POST", "/-/unlock", form.Encode(), "Content-Type", "application/x-www-form-urlencoded")
}

func (c *client) want(r response, status int, bodyOrLocation string) {
	c.t.Helper()
	got := r.body
	if r.location != "" {
		got = r.location
	}
	if r.status != status || !strings.Contains(got, bodyOrLocation) || (r.location != "" && got != bodyOrLocation) {
		c.t.Errorf("got %d %.200q, want %d %q", r.status, got, status, bodyOrLocation)
	}
}

func TestServingFiles(t *testing.T) {
	c := newClient(t, map[string]string{
		"a/index.html": "page a", "a/app.js": "js", "a/docs/index.html": "docs", "a/empty/x.txt": "x", "a/.env": "secret",
		"мир/index.html": "world", "loose.txt": "secret",
	})
	c.want(c.do("GET", "/a", ""), 307, "/a/")
	c.want(c.do("GET", "/a?x=1&y=/z", ""), 307, "/a/?x=1&y=/z")
	c.want(c.do("GET", "/a/", ""), 200, "page a")
	c.want(c.do("GET", "/a/index.html", ""), 200, "page a")
	c.want(c.do("GET", "/a/app.js", ""), 200, "js")
	c.want(c.do("GET", "/a/docs", ""), 307, "/a/docs/")
	c.want(c.do("GET", "/a/docs/", ""), 200, "docs")
	c.want(c.do("GET", "/%D0%BC%D0%B8%D1%80/", ""), 200, "world")

	for _, path := range []string{"/a/app.js/", "/a/empty", "/a/empty/", "/a/.env", "/a/missing", "/nope", "/loose.txt", "/.shelf/state.json", "/a/%2e%2e/loose.txt"} {
		if r := c.do("GET", path, ""); r.status != 404 && r.status != 307 || strings.Contains(r.body, "secret") {
			t.Errorf("%s: got %d %.80q", path, r.status, r.body)
		}
	}
	c.want(c.do("POST", "/a/", ""), 405, "")

	r := c.do("GET", "/a/app.js", "")
	if !strings.HasPrefix(r.header.Get("Content-Type"), "text/javascript") || r.header.Get("Cache-Control") != "no-cache" {
		t.Errorf("headers = %v", r.header)
	}
	c.want(c.do("GET", "/a/app.js", "", "If-None-Match", r.header.Get("ETag")), 304, "")
}

func TestRootAbsolutePaths(t *testing.T) {
	c := newClient(t, map[string]string{
		"a/index.html": "a", "a/index.js": "a js", "a/b/style.css": "a css", "a/fonts/x.woff2": "font", "a/a/twice.js": "twice", "a/docs/index.html": "docs",
		"b/index.html": "b", "b/index.js": "b js", "b/style.css": "b css", "b/only-b.js": "x",
		"plain/index.html": "x",
	})
	// The same address leads to the files of whichever page asks.
	c.want(c.from("/a/", "/index.js"), 307, "/a/index.js")
	c.want(c.from("/b/", "/index.js"), 307, "/b/index.js")
	c.want(c.from("/a/", "/index.js?v=2"), 307, "/a/index.js?v=2")
	// A folder of the page wins over another page with the same name.
	c.want(c.from("/a/", "/b/style.css"), 307, "/a/b/style.css")
	c.want(c.from("/b/", "/b/style.css"), 200, "b css")
	// Files requested by a stylesheet or a module name that file as the referer.
	c.want(c.from("/a/b/style.css", "/fonts/x.woff2"), 307, "/a/fonts/x.woff2")
	// A folder may repeat the name of its page.
	c.want(c.from("/a/", "/a/twice.js"), 307, "/a/a/twice.js")
	c.want(c.from("/a/", "/a/index.js"), 200, "a js")
	// Links: to the page's own root and folders, and to other pages.
	c.want(c.from("/a/", "/"), 307, "/a/")
	c.want(c.from("/a/", "/docs/"), 307, "/a/docs/")
	c.want(c.from("/a/", "/plain/"), 200, "x")
	// Without a page there is nothing to resolve against.
	c.want(c.do("GET", "/index.js", ""), 404, "")
	c.want(c.from("/", "/index.js"), 404, "")
	c.want(c.from("/a/", "/only-b.js"), 404, "")
	c.want(c.do("GET", "/index.js", "", "Referer", "https://example.com/a/"), 404, "")
	c.want(c.from("/a/", "/../.shelf/state.json"), 307, "/.shelf/state.json")

	r := c.from("/a/", "/index.js")
	if r.header.Get("Cache-Control") != "no-store" {
		t.Error("redirects depend on the referer and must not be cached")
	}
}

func TestPagePassword(t *testing.T) {
	c := newClient(t, map[string]string{"a/index.html": "private a", "a/x.js": "private js", "b/index.html": "b"})
	admin := c.fresh().login()
	c.want(admin.do("PUT", "/-/api/pages/a/password", `{"password":""}`), 400, "Enter a password")
	c.want(admin.do("PUT", "/-/api/pages/a/password", `{"password":"sesame"}`), 200, `"locked":true`)

	for _, path := range []string{"/a/", "/a/x.js"} {
		r := c.do("GET", path, "")
		c.want(r, 401, "protected")
		if strings.Contains(r.body, "private") {
			t.Errorf("%s leaks its content", path)
		}
	}
	c.want(c.from("/a/", "/x.js"), 404, "") // must not reveal that the file exists
	c.want(c.do("GET", "/b/", ""), 200, "b")
	c.want(admin.do("GET", "/a/", ""), 200, "private a")

	c.want(c.unlock("a", "wrong", "/a/"), 401, "Wrong password")
	c.want(c.unlock("a", "sesame", "/a/x.js?q=1"), 303, "/a/x.js?q=1")
	r := c.do("GET", "/a/", "")
	c.want(r, 200, "private a")
	if r.header.Get("Cache-Control") != "private, no-cache" {
		t.Error("shared caches must not keep protected files")
	}
	c.want(c.from("/a/", "/x.js"), 307, "/a/x.js")

	// A renamed page stays protected, a changed password signs visitors out.
	c.want(admin.do("PATCH", "/-/api/pages/a", `{"name":"c"}`), 200, `"locked":true`)
	c.want(c.do("GET", "/c/", ""), 401, "protected")
	c.want(c.unlock("c", "sesame", ""), 303, "/c/")
	c.want(admin.do("PUT", "/-/api/pages/c/password", `{"password":"other"}`), 200, "")
	c.want(c.do("GET", "/c/", ""), 401, "protected")
	c.want(admin.do("DELETE", "/-/api/pages/c/password", ""), 200, `"locked":false`)
	c.want(c.do("GET", "/c/", ""), 200, "private a")
}

func TestUnlockNeverRedirectsElsewhere(t *testing.T) {
	c := newClient(t, map[string]string{"a/index.html": "a", "b/index.html": "b"})
	c.fresh().login().do("PUT", "/-/api/pages/a/password", `{"password":"sesame"}`)
	for _, next := range []string{"https://evil.example/a/", "//evil.example/a/", "/b/", "/", "", "javascript:alert(1)", "\\\\evil.example"} {
		if r := c.unlock("a", "sesame", next); r.location != "/a/" {
			t.Errorf("next=%q redirects to %q", next, r.location)
		}
	}
}

func TestDashboardAccess(t *testing.T) {
	c := newClient(t, map[string]string{"secret-page/index.html": "x"})
	c.want(c.do("GET", "/", ""), 200, "Master password")
	for _, call := range [][3]string{
		{"GET", "/-/api/pages"}, {"DELETE", "/-/api/pages/secret-page"}, {"PATCH", "/-/api/pages/secret-page", "{}"},
		{"PUT", "/-/api/pages/secret-page/password", "{}"}, {"POST", "/-/api/pages/x/upload?mode=create"},
		{"GET", "/-/api/pages/secret-page/files"}, {"DELETE", "/-/api/pages/secret-page/files?path=index.html"},
	} {
		c.want(c.do(call[0], call[1], call[2]), 401, "Sign in")
	}
	c.want(c.do("GET", "/-/api/pages", "", "Cookie", "shelf_admin=9999999999.forged"), 401, "")

	c.want(c.do("POST", "/-/api/login", `{"password":"wrong"}`), 401, "Wrong password")
	c.login()
	c.want(c.do("GET", "/", ""), 200, "Sign out")
	c.want(c.do("GET", "/-/api/pages", ""), 200, "secret-page")
	c.want(c.do("DELETE", "/-/api/pages/secret-page", "", "Sec-Fetch-Site", "cross-site"), 403, "")
	c.do("POST", "/-/api/logout", "")
	c.want(c.do("GET", "/-/api/pages", ""), 401, "")
}

func TestLoginIsRateLimited(t *testing.T) {
	c := newClient(t, nil)
	for range maxFailures {
		c.want(c.do("POST", "/-/api/login", `{"password":"wrong"}`), 401, "")
	}
	c.want(c.do("POST", "/-/api/login", `{"password":"`+master+`"}`), 429, "Too many attempts")
}

func TestClientIP(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "10.0.0.2:1234"
	r.Header.Set("X-Forwarded-For", "6.6.6.6, 203.0.113.7")
	if got := (&Server{}).clientIP(r); got != "10.0.0.2" {
		t.Errorf("without a trusted proxy: %s", got)
	}
	s := &Server{cfg: Config{TrustProxy: true}}
	if got := s.clientIP(r); got != "203.0.113.7" {
		t.Errorf("behind a proxy: %s", got)
	}
	r.Header.Set("X-Forwarded-For", "2001:db8:1:2:3:4:5:6")
	if got := s.clientIP(r); got != "2001:db8:1:2::" {
		t.Errorf("IPv6: %s", got)
	}
}

func form(t *testing.T, files map[string]string) (string, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for path, content := range files {
		part, err := w.CreateFormFile(path, "file")
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(part, content)
	}
	w.Close()
	return buf.String(), w.FormDataContentType()
}

func TestManagingAPage(t *testing.T) {
	c := newClient(t, nil).login()

	body, kind := form(t, map[string]string{"index.html": "v1", "js/app.js": "v1", "img/фото.txt": "v1"})
	c.want(c.do("POST", "/-/api/pages/site/upload?mode=create", body, "Content-Type", kind), 200, `"files":3`)
	c.want(c.do("POST", "/-/api/pages/site/upload?mode=create", body, "Content-Type", kind), 409, "already taken")
	c.want(c.do("GET", "/site/js/app.js", ""), 200, "v1")
	c.want(c.do("GET", "/site/img/%D1%84%D0%BE%D1%82%D0%BE.txt", ""), 200, "v1")

	body, kind = form(t, map[string]string{"app.js": "v2"})
	c.want(c.do("POST", "/-/api/pages/site/upload?mode=merge&dir=js", body, "Content-Type", kind), 200, `"files":3`)
	c.want(c.do("GET", "/site/js/app.js", ""), 200, "v2")

	c.want(c.do("PATCH", "/-/api/pages/site/files", `{"from":"js/app.js","to":"main.js"}`), 204, "")
	c.want(c.do("DELETE", "/-/api/pages/site/files?path=img/%D1%84%D0%BE%D1%82%D0%BE.txt", ""), 204, "")
	var list struct{ Files []store.File }
	json.Unmarshal([]byte(c.do("GET", "/-/api/pages/site/files", "").body), &list)
	if len(list.Files) != 2 || list.Files[0].Path != "index.html" || list.Files[1].Path != "main.js" {
		t.Errorf("files = %+v", list.Files)
	}

	c.want(c.do("PATCH", "/-/api/pages/site", `{"name":"../x"}`), 400, "Page names")
	c.want(c.do("PATCH", "/-/api/pages/site", `{"name":"blog"}`), 200, `"name":"blog"`)
	c.want(c.do("GET", "/site/", ""), 404, "")
	c.want(c.do("GET", "/blog/main.js", ""), 200, "v2")

	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	f, _ := zw.Create("dist/index.html")
	io.WriteString(f, "from zip")
	zw.Close()
	c.want(c.do("POST", "/-/api/pages/blog/upload?mode=replace", archive.String(), "Content-Type", "application/zip"), 200, `"files":1`)
	c.want(c.do("GET", "/blog/", ""), 200, "from zip")

	c.want(c.do("DELETE", "/-/api/pages/blog", ""), 204, "")
	c.want(c.do("GET", "/blog/", ""), 404, "")
}

func TestUploadErrors(t *testing.T) {
	c := newClient(t, map[string]string{"a/index.html": "old"}).login()
	body, kind := form(t, map[string]string{"index.html": strings.Repeat("x", 1<<20+1)})
	c.want(c.do("POST", "/-/api/pages/a/upload?mode=replace", body, "Content-Type", kind), 413, "too large")
	body, kind = form(t, map[string]string{"../../evil": "x"})
	c.want(c.do("POST", "/-/api/pages/a/upload?mode=merge", body, "Content-Type", kind), 400, "Invalid file path")
	body, kind = form(t, map[string]string{"index.html": "new"})
	c.want(c.do("POST", "/-/api/pages/a/upload?mode=replace", body[:len(body)-20], "Content-Type", kind), 400, "interrupted")
	c.want(c.do("POST", "/-/api/pages/a/upload?mode=what", body, "Content-Type", kind), 400, "Unknown upload mode")
	c.want(c.do("POST", "/-/api/pages/-/upload?mode=create", body, "Content-Type", kind), 400, "Page names")
	c.want(c.do("POST", "/-/api/pages/a/upload?mode=replace", "junk", "Content-Type", "application/zip"), 400, "ZIP")
	c.want(c.do("GET", "/a/", ""), 200, "old")
}

func TestSystemRoutes(t *testing.T) {
	c := newClient(t, nil)
	c.want(c.do("GET", "/-/health", ""), 200, "ok")
	c.want(c.do("GET", "/-/assets/base.css", ""), 200, "Sofia Sans")
	c.want(c.do("GET", "/-/assets/", ""), 404, "")
	c.want(c.do("GET", "/-/assets/dashboard.html", ""), 404, "")
	c.want(c.do("GET", "/-/whatever", ""), 404, "")
}
