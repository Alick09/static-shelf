package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Alick09/static-shelf/internal/store"
)

const (
	adminCookie  = "shelf_admin"
	adminSession = 7 * 24 * time.Hour
	pageSession  = 30 * 24 * time.Hour

	maxFailures   = 10
	failureWindow = 10 * time.Minute

	tooManyAttempts = "Too many attempts. Try again in a few minutes."
)

type unlockData struct {
	Page  string
	Next  string
	Error string
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	key := "admin|" + s.clientIP(r)
	if !s.limiter.attempt(key) {
		writeError(w, http.StatusTooManyRequests, tooManyAttempts)
		return
	}
	given := sha256.Sum256([]byte(body.Password))
	if subtle.ConstantTimeCompare(given[:], s.masterHash[:]) != 1 {
		slog.Warn("failed dashboard sign-in", "ip", s.clientIP(r))
		writeError(w, http.StatusUnauthorized, "Wrong password.")
		return
	}
	s.limiter.reset(key)
	s.setCookie(w, r, adminCookie, s.token(s.adminBinding(), adminSession), adminSession)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.setCookie(w, r, adminCookie, "", -time.Second)
	w.WriteHeader(http.StatusNoContent)
}

// handleUnlock is a plain form, so locked pages work without JavaScript.
func (s *Server) handleUnlock(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	page := r.PostFormValue("page")
	if !s.store.PageExists(page) {
		s.notFound(w)
		return
	}
	next := safeNext(page, r.PostFormValue("next"))
	hash := s.store.PasswordHash(page)
	if hash != "" {
		key := "page|" + page + "|" + s.clientIP(r)
		if !s.limiter.attempt(key) {
			s.render(w, http.StatusTooManyRequests, "unlock.html", unlockData{page, next, tooManyAttempts})
			return
		}
		if !store.CheckPassword(hash, r.PostFormValue("password")) {
			s.render(w, http.StatusUnauthorized, "unlock.html", unlockData{page, next, "Wrong password."})
			return
		}
		s.limiter.reset(key)
		s.setCookie(w, r, pageCookie(page), s.token(pageBinding(page, hash), pageSession), pageSession)
	}
	w.Header().Set("Location", next)
	w.WriteHeader(http.StatusSeeOther)
}

// safeNext keeps the redirect after unlocking inside the page.
func safeNext(page, next string) string {
	home := "/" + page + "/"
	u, err := url.Parse(next)
	if err != nil || !strings.HasPrefix(u.Path, home) {
		return (&url.URL{Path: home}).String()
	}
	return (&url.URL{Path: u.Path, RawQuery: u.RawQuery}).String()
}

func (s *Server) isAdmin(r *http.Request) bool {
	c, err := r.Cookie(adminCookie)
	return err == nil && s.validToken(s.adminBinding(), c.Value)
}

// canView reports whether the visitor may see a page: it is public, they
// have entered its password, or they are signed in to the dashboard.
func (s *Server) canView(r *http.Request, page string) bool {
	hash := s.store.PasswordHash(page)
	if hash == "" {
		return true
	}
	if c, err := r.Cookie(pageCookie(page)); err == nil && s.validToken(pageBinding(page, hash), c.Value) {
		return true
	}
	return s.isAdmin(r)
}

// Tokens are bound to the password they were issued for, so changing the
// password signs everybody out.
func (s *Server) adminBinding() string     { return "admin|" + hex.EncodeToString(s.masterHash[:]) }
func pageBinding(page, hash string) string { return "page|" + page + "|" + hash }

func pageCookie(page string) string {
	sum := sha256.Sum256([]byte(page))
	return "shelf_page_" + hex.EncodeToString(sum[:8])
}

func (s *Server) token(binding string, ttl time.Duration) string {
	expires := strconv.FormatInt(time.Now().Add(ttl).Unix(), 10)
	return expires + "." + s.sign(binding, expires)
}

func (s *Server) validToken(binding, token string) bool {
	expires, signature, ok := strings.Cut(token, ".")
	if !ok || !hmac.Equal([]byte(signature), []byte(s.sign(binding, expires))) {
		return false
	}
	unix, err := strconv.ParseInt(expires, 10, 64)
	return err == nil && time.Now().Unix() < unix
}

func (s *Server) sign(binding, expires string) string {
	mac := hmac.New(sha256.New, s.store.Secret())
	fmt.Fprintf(mac, "%s|%s", expires, binding)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *Server) setCookie(w http.ResponseWriter, r *http.Request, name, value string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		MaxAge:   int(ttl.Seconds()),
		HttpOnly: true,
		Secure:   s.isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
}

// limiter slows down password guessing.
type limiter struct {
	mu       sync.Mutex
	failures map[string]*failures
	now      func() time.Time
}

type failures struct {
	count int
	until time.Time
}

func newLimiter() *limiter {
	return &limiter{failures: map[string]*failures{}, now: time.Now}
}

// attempt counts a try before the password is checked, so parallel requests
// cannot slip past the limit. A correct password calls reset.
func (l *limiter) attempt(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	f := l.failures[key]
	if f == nil || now.After(f.until) {
		if len(l.failures) > 10_000 {
			for k, v := range l.failures {
				if now.After(v.until) {
					delete(l.failures, k)
				}
			}
		}
		f = &failures{until: now.Add(failureWindow)}
		l.failures[key] = f
	}
	f.count++
	return f.count <= maxFailures
}

func (l *limiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.failures, key)
}
