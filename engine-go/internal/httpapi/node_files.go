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

// Node file transfer (docs/SYNUS-API.md "VPS runtime"): attachments go to the
// node, files the agent created come back to chat.
func (s *server) registerNodeFiles(mux *http.ServeMux) {
	if s.deps.Link != nil && s.deps.Files != nil {
		s.deps.Link.SetFileStore(s.deps.Files)
	}
	// Multipart upload {task_id, file}; node token; scoped to a task of this
	// node; quota-checked. 201 {file}.
	mux.Handle("POST /api/node/files", s.nodeAuth(http.HandlerFunc(s.handleNodeFileUpload)))
	// Download an attachment of a run given to this node.
	mux.Handle("GET /api/node/files/{id}", s.nodeAuth(http.HandlerFunc(s.handleNodeFileDownload)))
}

func (s *server) handleNodeFileUpload(w http.ResponseWriter, r *http.Request) {
	if !s.needFiles(w) {
		return
	}
	node := nodeFrom(r.Context())
	if !s.nodeFileLimiter().Allow(node.ID) {
		w.Header().Set("Retry-After", "600")
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "this server is uploading too many files; try again later")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, files.MaxFileBytes+multipartOverhead)
	mr, err := r.MultipartReader()
	if err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid_upload", "expected a multipart/form-data upload with task_id and file")
		return
	}
	var (
		taskID, name, ctype string
		data                []byte
		have                bool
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
		case "task_id":
			b, _ := io.ReadAll(io.LimitReader(part, 200))
			taskID = strings.TrimSpace(string(b))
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
	if taskID == "" {
		writeErrCode(w, http.StatusBadRequest, "invalid_upload", "missing task_id")
		return
	}
	if !have {
		writeErrCode(w, http.StatusBadRequest, "invalid_upload", "missing file field")
		return
	}
	if len(data) == 0 {
		writeErrCode(w, http.StatusBadRequest, "empty_file", "the file is empty")
		return
	}
	// The task must be the node owner's and assigned to THIS node.
	task, err := s.deps.Store.GetTask(r.Context(), node.UserID, taskID)
	if errors.Is(err, contracts.ErrNotFound) || (err == nil && task.NodeID != node.ID) {
		writeErrCode(w, http.StatusNotFound, "not_found", "task not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load task")
		return
	}
	budget := s.nodeBudget()
	if !budget.fits(node.ID, int64(len(data))) {
		w.Header().Set("Retry-After", "3600")
		writeErrCode(w, http.StatusTooManyRequests, "node_daily_budget", "this server reached its daily file upload limit (200 MB)")
		return
	}
	f, err := s.deps.Files.Put(r.Context(), files.File{
		UserID: node.UserID, Name: name, Mime: uploadMime(ctype, name, data), TaskID: task.ID, ThreadID: task.ThreadID,
	}, data)
	switch {
	case errors.Is(err, files.ErrTooLarge):
		writeErrCode(w, http.StatusRequestEntityTooLarge, "file_too_large", "files can be at most 20 MB")
		return
	case errors.Is(err, files.ErrQuota):
		writeErrCode(w, http.StatusRequestEntityTooLarge, "quota_exceeded", "the owner's 500 MB file storage is full")
		return
	case err != nil:
		log.Printf("httpapi: node file store: %v", err)
		writeErr(w, http.StatusInternalServerError, "could not store the file")
		return
	}
	budget.charge(node.ID, int64(len(data)))
	writeJSON(w, http.StatusCreated, map[string]any{"file": wire.FileOf(f)})
}

// nodeMayReadFile: the file is the owner's and tied to this node, either
// produced by one of its tasks or attached in a thread it works on.
func (s *server) nodeMayReadFile(r *http.Request, node contracts.Node, f files.File) bool {
	if f.UserID != "" && f.UserID != node.UserID {
		return false
	}
	tasks, err := s.deps.Store.ListTasks(r.Context(), node.UserID, "")
	if err != nil {
		return false
	}
	for _, t := range tasks {
		if t.NodeID != node.ID {
			continue
		}
		if f.TaskID != "" {
			if f.TaskID == t.ID {
				return true
			}
			continue
		}
		if f.ThreadID != "" && f.ThreadID == t.ThreadID {
			return true
		}
	}
	return false
}

func (s *server) handleNodeFileDownload(w http.ResponseWriter, r *http.Request) {
	if !s.needFiles(w) {
		return
	}
	node := nodeFrom(r.Context())
	id := r.PathValue("id")
	if !files.ValidID(id) {
		writeErrCode(w, http.StatusNotFound, "file_not_found", "no such file")
		return
	}
	f, data, err := s.deps.Files.Get(r.Context(), node.UserID, id)
	if errors.Is(err, files.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "file_not_found", "no such file")
		return
	}
	if err != nil {
		log.Printf("httpapi: node file load: %v", err)
		writeErr(w, http.StatusInternalServerError, "could not load the file")
		return
	}
	if !s.nodeMayReadFile(r, node, f) {
		writeErrCode(w, http.StatusNotFound, "file_not_found", "no such file")
		return
	}
	h := w.Header()
	h.Set("Content-Type", f.Mime)
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": f.Name}))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, no-store")
	h.Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
