package hubapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/synus/link/internal/httpx"
)

// File size limits of the node file API (docs/SYNUS-API.md "VPS runtime").
const (
	// MaxUploadBytes is the hub's per-file upload cap.
	MaxUploadBytes int64 = 20 << 20
	// MaxAttachmentBytes caps one attachment download (a little above the upload cap).
	MaxAttachmentBytes int64 = 32 << 20
)

// ErrFileTooLarge is returned when a file is over the cap (locally or by a 413).
var ErrFileTooLarge = errors.New("file is too large")

// FileURL is /api/node/files/{id}.
func FileURL(hubURL, id string) string {
	return strings.TrimRight(hubURL, "/") + "/api/node/files/" + url.PathEscape(id)
}

// UploadFile sends the file at path to POST /api/node/files for taskID (multipart
// fields task_id and file) with the node token and returns the new file id. name
// is the file name shown in chat (default: the base name of path). Files over
// maxBytes (default MaxUploadBytes) are refused without being read.
func UploadFile(ctx context.Context, hc *http.Client, hubURL, nodeToken, taskID, path, name string, maxBytes int64) (string, error) {
	if maxBytes <= 0 {
		maxBytes = MaxUploadBytes
	}
	if name == "" {
		name = filepath.Base(path)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return UploadOpenFile(ctx, hc, hubURL, nodeToken, taskID, f, name, maxBytes)
}

// UploadOpenFile is UploadFile for a file the caller already opened (and checked), so the
// bytes sent are those of that exact file even if its path changes meanwhile. f is not closed.
func UploadOpenFile(ctx context.Context, hc *http.Client, hubURL, nodeToken, taskID string, f *os.File, name string, maxBytes int64) (string, error) {
	if maxBytes <= 0 {
		maxBytes = MaxUploadBytes
	}
	if name == "" {
		name = filepath.Base(f.Name())
	}
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", errors.New("not a regular file")
	}
	if fi.Size() > maxBytes {
		return "", ErrFileTooLarge
	}
	if fi.Size() == 0 {
		return "", errors.New("file is empty")
	}
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		err := mw.WriteField("task_id", taskID)
		if err == nil {
			var part io.Writer
			part, err = mw.CreateFormFile("file", name)
			if err == nil {
				// One byte over the cap makes a file that grew while reading fail.
				var n int64
				n, err = io.Copy(part, io.LimitReader(f, maxBytes+1))
				if err == nil && n > maxBytes {
					err = ErrFileTooLarge
				}
			}
		}
		if err == nil {
			err = mw.Close()
		}
		_ = pw.CloseWithError(err)
	}()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(hubURL, "/")+"/api/node/files", pr)
	if err != nil {
		_ = pr.Close()
		return "", err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+nodeToken)
	if hc == nil {
		hc = httpx.Client(0, false)
	}
	resp, err := hc.Do(req)
	if err != nil {
		_ = pr.Close()
		if errors.Is(err, ErrFileTooLarge) {
			return "", ErrFileTooLarge
		}
		return "", fmt.Errorf("upload: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusRequestEntityTooLarge {
		return "", ErrFileTooLarge
	}
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("hub rejected the file (%d): %s", resp.StatusCode, ErrorMessage(body))
	}
	var out struct {
		ID   string `json:"id"`
		File struct {
			ID string `json:"id"`
		} `json:"file"`
	}
	if json.Unmarshal(body, &out) != nil {
		return "", errors.New("hub returned an invalid upload response")
	}
	if out.File.ID != "" {
		return out.File.ID, nil
	}
	if out.ID != "" {
		return out.ID, nil
	}
	return "", errors.New("hub returned an invalid upload response")
}

// DownloadFile fetches attachment id into destPath (0600) with the node token.
func DownloadFile(ctx context.Context, hc *http.Client, hubURL, nodeToken, id, destPath string, maxBytes int64) error {
	if maxBytes <= 0 {
		maxBytes = MaxAttachmentBytes
	}
	if hc == nil {
		hc = httpx.Client(5*time.Minute, false)
	}
	_, err := Download(ctx, hc, FileURL(hubURL, id), nodeToken, destPath, maxBytes)
	if errors.Is(err, ErrTooLarge) {
		return ErrFileTooLarge
	}
	return err
}
