package server

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/Alick09/static-shelf/internal/store"
)

// servePages answers everything outside /-/.
//
// A page may refer to its files with root-absolute paths, as if it had a
// domain of its own: the page /blog can ask for /style.css. Such a request is
// recognized by its Referer and redirected to /blog/style.css. A redirect,
// unlike serving the file in place, gives every file one URL. That keeps
// browser caches of different pages apart, and makes requests from inside
// stylesheets and modules carry a Referer that still names the page.
func (s *Server) servePages(w http.ResponseWriter, r *http.Request) {
	clean := path.Clean(r.URL.Path)
	if strings.HasSuffix(r.URL.Path, "/") && clean != "/" {
		clean += "/"
	}
	if clean != r.URL.Path {
		redirect(w, r, clean)
		return
	}

	name, rest, hasSlash := strings.Cut(clean[1:], "/")
	from := s.refererPage(r)

	if from != "" && from != name && s.store.Has(from, clean) {
		redirect(w, r, "/"+from+clean)
		return
	}
	if name == "" {
		s.serveDashboard(w, r)
		return
	}
	if !s.store.PageExists(name) {
		s.notFound(w)
		return
	}
	if !hasSlash {
		redirect(w, r, clean+"/")
		return
	}
	if !s.canView(r, name) {
		s.render(w, http.StatusUnauthorized, "unlock.html", unlockData{Page: name, Next: r.URL.RequestURI()})
		return
	}
	// A page may contain a folder with its own name: /blog asking for /blog/a.css.
	if from == name && !s.store.Has(name, rest) && s.store.Has(name, clean) {
		redirect(w, r, "/"+name+clean)
		return
	}
	s.serveFile(w, r, name, rest)
}

// refererPage returns the page that caused a request, or "". Locked pages
// count only once unlocked; otherwise a forged header would reveal their files.
func (s *Server) refererPage(r *http.Request) string {
	ref, err := url.Parse(r.Referer())
	if err != nil || ref.Host == "" || ref.Host != r.Host {
		return ""
	}
	name, _, _ := strings.Cut(strings.TrimPrefix(ref.Path, "/"), "/")
	if name == "" || !s.store.PageExists(name) || !s.canView(r, name) {
		return ""
	}
	return name
}

func (s *Server) serveFile(w http.ResponseWriter, r *http.Request, name, rel string) {
	isFolderURL := rel == "" || strings.HasSuffix(rel, "/")
	f, info, err := s.store.OpenFile(name, rel)
	switch {
	case errors.Is(err, store.ErrIsDir) && isFolderURL:
		f, info, err = s.store.OpenFile(name, path.Join(rel, "index.html"))
	case errors.Is(err, store.ErrIsDir):
		if s.store.Has(name, rel) {
			redirect(w, r, r.URL.Path+"/")
			return
		}
	case err == nil && isFolderURL:
		f.Close()
		err = store.ErrNotFound
	}
	if err != nil {
		s.notFound(w)
		return
	}
	defer f.Close()

	h := w.Header()
	h.Set("ETag", fmt.Sprintf(`"%x-%x"`, info.ModTime().UnixNano(), info.Size()))
	// Browsers may keep files but ask before reuse, so updates show at once.
	if s.store.PasswordHash(name) != "" {
		h.Set("Cache-Control", "private, no-cache")
	} else {
		h.Set("Cache-Control", "no-cache")
	}
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

func (s *Server) serveDashboard(w http.ResponseWriter, r *http.Request) {
	if s.isAdmin(r) {
		s.render(w, http.StatusOK, "dashboard.html", nil)
		return
	}
	s.render(w, http.StatusOK, "login.html", nil)
}

func (s *Server) notFound(w http.ResponseWriter) {
	s.render(w, http.StatusNotFound, "notfound.html", nil)
}

// redirect sends the visitor to another path on this host, keeping the query.
// The answer depends on the Referer, so it must never be cached.
func redirect(w http.ResponseWriter, r *http.Request, to string) {
	target := url.URL{Path: to, RawQuery: r.URL.RawQuery}
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Vary", "Referer")
	h.Set("Location", target.String())
	w.WriteHeader(http.StatusTemporaryRedirect)
}
