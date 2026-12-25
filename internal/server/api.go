package server

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"

	"github.com/Alick09/static-shelf/internal/store"
)

// errHandled means the handler has already written an error response.
var errHandled = errors.New("handled")

func (s *Server) listPages(w http.ResponseWriter, _ *http.Request) error {
	pages, err := s.store.List()
	if err != nil {
		return err
	}
	return writeJSON(w, map[string]any{"pages": pages, "maxUpload": s.cfg.MaxUpload})
}

func (s *Server) renamePage(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &body) {
		return errHandled
	}
	if err := s.store.RenamePage(r.PathValue("page"), body.Name); err != nil {
		return err
	}
	return s.writePage(w, body.Name)
}

func (s *Server) deletePage(w http.ResponseWriter, r *http.Request) error {
	if err := s.store.DeletePage(r.PathValue("page")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) setPassword(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &body) {
		return errHandled
	}
	if body.Password == "" {
		writeError(w, http.StatusBadRequest, "Enter a password.")
		return errHandled
	}
	page := r.PathValue("page")
	if err := s.store.SetPassword(page, body.Password); err != nil {
		return err
	}
	return s.writePage(w, page)
}

func (s *Server) removePassword(w http.ResponseWriter, r *http.Request) error {
	page := r.PathValue("page")
	if err := s.store.SetPassword(page, ""); err != nil {
		return err
	}
	return s.writePage(w, page)
}

func (s *Server) listFiles(w http.ResponseWriter, r *http.Request) error {
	files, err := s.store.Files(r.PathValue("page"))
	if err != nil {
		return err
	}
	return writeJSON(w, map[string]any{"files": files})
}

func (s *Server) moveFile(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if !readJSON(w, r, &body) {
		return errHandled
	}
	if err := s.store.MoveFile(r.PathValue("page"), body.From, body.To); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) deleteFile(w http.ResponseWriter, r *http.Request) error {
	if err := s.store.DeleteFile(r.PathValue("page"), r.URL.Query().Get("path")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// upload accepts either a ZIP archive as the raw body or a multipart form.
// In a form, the field name of each file is its path inside the page: browsers
// strip folders from file names, but leave field names alone.
//
// Query: mode=create|replace|merge, dir=target folder for merge.
func (s *Server) upload(w http.ResponseWriter, r *http.Request) error {
	page := r.PathValue("page")
	mode := store.Mode(r.URL.Query().Get("mode"))
	switch exists := s.store.PageExists(page); {
	case mode != store.Create && mode != store.Replace && mode != store.Merge:
		writeError(w, http.StatusBadRequest, "Unknown upload mode.")
		return errHandled
	case !store.ValidName(page):
		return store.ErrInvalidName
	case mode == store.Create && exists:
		return store.ErrExists
	case mode != store.Create && !exists:
		return store.ErrNotFound
	}

	// Leave some room for multipart headers; the store enforces the exact limit.
	r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxUpload+16<<20)
	up, err := s.store.NewUpload(s.cfg.MaxUpload)
	if err != nil {
		return err
	}
	defer up.Close()

	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if kind == "application/zip" {
		err = up.AddZip(r.Body)
	} else {
		err = addForm(up, r)
	}
	if err != nil {
		return err
	}
	if err := up.Commit(page, mode, r.URL.Query().Get("dir")); err != nil {
		return err
	}
	return s.writePage(w, page)
}

func addForm(up *store.Upload, r *http.Request) error {
	form, err := r.MultipartReader()
	if err != nil {
		return errBadForm
	}
	for {
		part, err := form.NextPart()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return formError(err)
		}
		if part.FileName() == "" {
			continue
		}
		if err := up.Add(part.FormName(), part); err != nil {
			return formError(err)
		}
	}
}

var errBadForm = errors.New("bad form")

func formError(err error) error {
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return errBadForm // the connection was cut
	}
	return err
}

func (s *Server) writePage(w http.ResponseWriter, name string) error {
	page, err := s.store.Page(name)
	if err != nil {
		return err
	}
	return writeJSON(w, page)
}

// apiError turns an error into a message the dashboard can show as it is.
func (s *Server) apiError(w http.ResponseWriter, r *http.Request, err error) {
	var tooLarge *http.MaxBytesError
	status, message := http.StatusInternalServerError, ""
	switch {
	case errors.Is(err, errHandled):
		return
	case errors.Is(err, store.ErrNotFound):
		status, message = http.StatusNotFound, "This page or file no longer exists."
	case errors.Is(err, store.ErrExists):
		status, message = http.StatusConflict, "This name is already taken."
	case errors.Is(err, store.ErrInvalidName):
		status, message = http.StatusBadRequest, "Page names cannot be empty, start with a dot, contain slashes or be longer than 100 characters."
	case errors.Is(err, store.ErrInvalidPath), errors.Is(err, store.ErrConflict):
		status, message = http.StatusBadRequest, sentence(err)
	case errors.Is(err, store.ErrEmpty):
		status, message = http.StatusBadRequest, "The upload contains no files."
	case errors.Is(err, store.ErrTooLarge), errors.As(err, &tooLarge):
		status, message = http.StatusRequestEntityTooLarge, "The upload is too large. MAX_UPLOAD_MB sets the limit."
	case errors.Is(err, errBadForm):
		status, message = http.StatusBadRequest, "The upload was interrupted. Try again."
	default:
		slog.Error("request failed", "method", r.Method, "path", r.URL.Path, "error", err)
		message = "The server could not do this: " + err.Error()
	}
	writeError(w, status, message)
}

func sentence(err error) string {
	text := err.Error()
	return strings.ToUpper(text[:1]) + text[1:] + "."
}

func readJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(into); err != nil {
		writeError(w, http.StatusBadRequest, "The request is not valid JSON.")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, data any) error {
	w.Header().Set("Content-Type", "application/json")
	return json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}
