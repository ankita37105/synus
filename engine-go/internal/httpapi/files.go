package httpapi

import (
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/files"
	"github.com/synus/hub/internal/wire"
)

// multipartOverhead is the slack above the file limit for boundaries and form fields.
const multipartOverhead = 1 << 20

// registerFiles mounts /api/files (docs/SYNUS-API.md "Files").
func (s *server) registerFiles(mux *http.ServeMux) {
	mux.Handle("GET /api/files", s.auth(http.HandlerFunc(s.handleListFiles)))
	mux.Handle("POST /api/files", s.auth(http.HandlerFunc(s.handleUploadFile)))
	mux.Handle("GET /api/files/{id}/download", s.auth(http.HandlerFunc(s.handleDownloadFile)))
	mux.Handle("DELETE /api/files/{id}", s.auth(http.HandlerFunc(s.handleDeleteFile)))
}

func (s *server) needFiles(w http.ResponseWriter) bool {
	if s.deps.Files == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "files_unavailable", "file storage is not configured")
		return false
	}
	return true
}

func (s *server) handleListFiles(w http.ResponseWriter, r *http.Request) {
	if !s.needFiles(w) {
		return
	}
	list, err := s.deps.Files.List(r.Context(), userIDFrom(r.Context()), r.URL.Query().Get("thread_id"))
	if err != nil {
		log.Printf("httpapi: list files: %v", err)
		writeErr(w, http.StatusInternalServerError, "could not load files")
		return
	}
	out := make([]wire.File, 0, len(list))
	for _, f := range list {
		out = append(out, wire.FileOf(f))
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": out})
}

func (s *server) handleUploadFile(w http.ResponseWriter, r *http.Request) {
	if !s.needFiles(w) {
		return
	}
	userID := userIDFrom(r.Context())
	r.Body = http.MaxBytesReader(w, r.Body, files.MaxFileBytes+multipartOverhead)
	mr, err := r.MultipartReader()
	if err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid_upload", "expected a multipart/form-data upload with a file field")
		return
	}
	var (
		threadID string
		name     string
		ctype    string
		data     []byte
		have     bool
	)
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			s.uploadReadErr(w, err)
			return
		}
		switch part.FormName() {
		case "thread_id":
			b, _ := io.ReadAll(io.LimitReader(part, 200))
			threadID = strings.TrimSpace(string(b))
		case "file":
			if have {
				break
			}
			name = part.FileName()
			ctype = part.Header.Get("Content-Type")
			b, err := io.ReadAll(io.LimitReader(part, files.MaxFileBytes+1))
			if err != nil {
				s.uploadReadErr(w, err)
				return
			}
			if len(b) > files.MaxFileBytes {
				writeErrCode(w, http.StatusRequestEntityTooLarge, "file_too_large", "files can be at most 20 MB")
				return
			}
			data, have = b, true
		}
		_ = part.Close()
	}
	if !have {
		writeErrCode(w, http.StatusBadRequest, "invalid_upload", "missing file field")
		return
	}
	if len(data) == 0 {
		writeErrCode(w, http.StatusBadRequest, "empty_file", "the file is empty")
		return
	}
	if threadID != "" {
		if _, err := s.deps.Store.GetThread(r.Context(), userID, threadID); errors.Is(err, contracts.ErrNotFound) {
			writeErrCode(w, http.StatusNotFound, "not_found", "thread not found")
			return
		} else if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not load thread")
			return
		}
	}
	f, err := s.deps.Files.Put(r.Context(), files.File{UserID: userID, Name: name, Mime: uploadMime(ctype, name, data), ThreadID: threadID}, data)
	switch {
	case errors.Is(err, files.ErrTooLarge):
		writeErrCode(w, http.StatusRequestEntityTooLarge, "file_too_large", "files can be at most 20 MB")
		return
	case errors.Is(err, files.ErrQuota):
		writeErrCode(w, http.StatusRequestEntityTooLarge, "quota_exceeded", "your 500 MB file storage is full; delete some files first")
		return
	case err != nil:
		log.Printf("httpapi: store file: %v", err)
		writeErr(w, http.StatusInternalServerError, "could not store the file")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"file": wire.FileOf(f)})
}

func (s *server) uploadReadErr(w http.ResponseWriter, err error) {
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		writeErrCode(w, http.StatusRequestEntityTooLarge, "file_too_large", "files can be at most 20 MB")
		return
	}
	writeErrCode(w, http.StatusBadRequest, "invalid_upload", "could not read the upload")
}

// uploadMime picks a stored content type: the client's when it parses, else a
// sniffed one. (Downloads are always attachments with nosniff.)
func uploadMime(header, name string, data []byte) string {
	if mt, _, err := mime.ParseMediaType(header); err == nil && mt != "" && mt != "application/octet-stream" {
		return mt
	}
	if i := strings.LastIndex(name, "."); i >= 0 {
		if mt := mime.TypeByExtension(strings.ToLower(name[i:])); mt != "" {
			base, _, _ := mime.ParseMediaType(mt)
			if base != "" {
				return base
			}
		}
	}
	mt, _, _ := mime.ParseMediaType(http.DetectContentType(data))
	if mt == "" {
		mt = "application/octet-stream"
	}
	return mt
}

func (s *server) handleDownloadFile(w http.ResponseWriter, r *http.Request) {
	if !s.needFiles(w) {
		return
	}
	f, data, err := s.deps.Files.Get(r.Context(), userIDFrom(r.Context()), r.PathValue("id"))
	if errors.Is(err, files.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "file_not_found", "no such file")
		return
	}
	if err != nil {
		log.Printf("httpapi: load file: %v", err)
		writeErr(w, http.StatusInternalServerError, "could not load the file")
		return
	}
	h := w.Header()
	h.Set("Content-Type", f.Mime)
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": f.Name}))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cache-Control", "private, no-store")
	h.Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *server) handleDeleteFile(w http.ResponseWriter, r *http.Request) {
	if !s.needFiles(w) {
		return
	}
	err := s.deps.Files.Delete(r.Context(), userIDFrom(r.Context()), r.PathValue("id"))
	if errors.Is(err, files.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "file_not_found", "no such file")
		return
	}
	if err != nil {
		log.Printf("httpapi: delete file: %v", err)
		writeErr(w, http.StatusInternalServerError, "could not delete the file")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
