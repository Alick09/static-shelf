// Package server is the HTTP side of Static Shelf: it serves pages, asks for
// passwords and provides the dashboard with its API.
//
// Everything that belongs to the service itself lives under /-/, so page
// names never clash with it.
package server

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"html/template"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"strings"

	"github.com/Alick09/static-shelf/internal/store"
)

//go:embed web
var webFiles embed.FS

var templates = template.Must(template.ParseFS(webFiles, "web/*.html"))

// Config holds the settings of a Server.
type Config struct {
	MasterPassword string
	MaxUpload      int64 // bytes
	TrustProxy     bool  // believe X-Forwarded-For and X-Forwarded-Proto
}

// Server implements http.Handler.
type Server struct {
	store      *store.Store
	cfg        Config
	masterHash [32]byte
	limiter    *limiter
	system     http.Handler // everything under /-/
}

func init() {
	// The minimal image has no system MIME table.
	for ext, kind := range map[string]string{
		".aac": "audio/aac", ".flac": "audio/flac", ".ico": "image/x-icon", ".m4a": "audio/mp4",
		".md": "text/markdown; charset=utf-8", ".mp3": "audio/mpeg", ".mp4": "video/mp4",
		".ogg": "audio/ogg", ".otf": "font/otf", ".ttf": "font/ttf", ".txt": "text/plain; charset=utf-8",
		".wav": "audio/wav", ".webm": "video/webm", ".webmanifest": "application/manifest+json",
		".woff": "font/woff", ".woff2": "font/woff2", ".zip": "application/zip", ".glb": "model/gltf-binary",
		".csv": "text/csv; charset=utf-8", ".map": "application/json",
	} {
		_ = mime.AddExtensionType(ext, kind)
	}
}

// New creates the handler for a store.
func New(st *store.Store, cfg Config) *Server {
	s := &Server{
		store:      st,
		cfg:        cfg,
		masterHash: sha256.Sum256([]byte(cfg.MasterPassword)),
		limiter:    newLimiter(),
	}
	s.system = s.systemRoutes()
	return s
}

func (s *Server) systemRoutes() http.Handler {
	mux := http.NewServeMux()
	assets, _ := fs.Sub(webFiles, "web")
	files := http.StripPrefix("/-/assets/", http.FileServerFS(assets))

	mux.HandleFunc("GET /-/health", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /-/assets/{file...}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("file")
		if name == "" || strings.HasSuffix(name, "/") || strings.HasSuffix(name, ".html") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "max-age=300")
		files.ServeHTTP(w, r)
	})
	mux.HandleFunc("POST /-/unlock", s.handleUnlock)
	mux.HandleFunc("POST /-/api/login", s.handleLogin)
	mux.HandleFunc("POST /-/api/logout", s.handleLogout)

	admin := func(pattern string, h func(http.ResponseWriter, *http.Request) error) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if !s.isAdmin(r) {
				writeError(w, http.StatusUnauthorized, "Sign in to continue.")
				return
			}
			if err := h(w, r); err != nil {
				s.apiError(w, r, err)
			}
		})
	}
	admin("GET /-/api/pages", s.listPages)
	admin("PATCH /-/api/pages/{page}", s.renamePage)
	admin("DELETE /-/api/pages/{page}", s.deletePage)
	admin("PUT /-/api/pages/{page}/password", s.setPassword)
	admin("DELETE /-/api/pages/{page}/password", s.removePassword)
	admin("POST /-/api/pages/{page}/upload", s.upload)
	admin("GET /-/api/pages/{page}/files", s.listFiles)
	admin("PATCH /-/api/pages/{page}/files", s.moveFile)
	admin("DELETE /-/api/pages/{page}/files", s.deleteFile)

	return http.NewCrossOriginProtection().Handler(mux)
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	switch {
	case r.URL.Path == "/-" || strings.HasPrefix(r.URL.Path, "/-/"):
		h.Set("Cache-Control", "no-store")
		s.system.ServeHTTP(w, r)
	case r.Method != http.MethodGet && r.Method != http.MethodHead:
		h.Set("Allow", "GET, HEAD")
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	default:
		s.servePages(w, r)
	}
}

// render writes one of the service's own HTML pages.
func (s *Server) render(w http.ResponseWriter, status int, name string, data any) {
	var buf bytes.Buffer
	if err := templates.ExecuteTemplate(&buf, name, data); err != nil {
		slog.Error("render page", "template", name, "error", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	h.Set("X-Robots-Tag", "noindex")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

// clientIP returns the visitor's address, used to limit password attempts.
func (s *Server) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if s.cfg.TrustProxy {
		// Only the last entry was written by the proxy; the client can forge the rest.
		values := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		if last := strings.TrimSpace(values[len(values)-1]); net.ParseIP(last) != nil {
			host = last
		}
	}
	if ip := net.ParseIP(host); ip != nil && ip.To4() == nil {
		return ip.Mask(net.CIDRMask(64, 128)).String() // one IPv6 customer owns a whole /64
	}
	return host
}

func (s *Server) isHTTPS(r *http.Request) bool {
	return r.TLS != nil || s.cfg.TrustProxy && r.Header.Get("X-Forwarded-Proto") == "https"
}
