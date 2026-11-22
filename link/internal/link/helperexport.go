package link

// Helper files on an installed server. synus-link runs with ProtectHome=true and cannot read
// /home/synus, so it cannot open the files a helper wrote there. Like every other change inside the
// agent home it goes through the spool: an export_files job runs as the agent user (synus-apply),
// resolves each path with the same scope rules as the direct path (resolveAgentFile), and copies
// the file into the spool's blobs/ directory (group synus-spool, mode 0640). The link uploads each
// copy and removes it. The agent unit cannot see the spool at all (InaccessiblePaths), so a copy
// cannot be swapped after the check.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/synus/link/internal/spool"
)

const (
	helperBlobPrefix = "helper-"
	maxExportPath    = 1024 // bytes of one path in the job and its reply (the reply is capped at 64 KiB)
	exportJobTimeout = 2 * time.Minute
)

type exportArgs struct {
	Task    string   `json:"task"`
	WorkDir string   `json:"work_dir,omitempty"`
	Thread  string   `json:"thread,omitempty"` // quick chat without a project: ~/synus/chats/<thread>/ is allowed
	Since   int64    `json:"since,omitempty"`  // unix ms: files last modified before are skipped (0 = no check)
	Paths   []string `json:"paths"`
	Max     int64    `json:"max"`   // one file
	Total   int64    `json:"total"` // all files of this job
}

type exportedFile struct {
	Path string `json:"path"`           // as the helper reported it
	Real string `json:"real,omitempty"` // resolved path (two spellings of one file upload once)
	Blob string `json:"blob"` // "" for a file that was skipped (Skip says why)
	Size int64  `json:"size"`
	Skip string `json:"skip,omitempty"`
}

// maxSkipPath bounds a skipped path in the reply (the base name is kept), so the reply stays
// under the spool's 64 KiB cap.
const maxSkipPath = 256

// helperFileExporter is implemented by stores that reach the agent home through the spool.
type helperFileExporter interface {
	ExportFiles(ctx context.Context, a exportArgs) ([]exportedFile, error)
	OpenExported(name string) (*os.File, error)
	RemoveExported(name string)
}

// projectsRootFor is the projects root of the agent whose home is home (SYNUS_HOME).
func projectsRootFor(home string) string {
	if root := strings.TrimSpace(os.Getenv(ProjectsDirEnv)); root != "" {
		return filepath.Clean(root)
	}
	return filepath.Join(filepath.Dir(filepath.Clean(home)), "synus", "projects")
}

// ExportHelperFiles runs as the agent user (spool job export_files): it copies the helper files
// the scope allows into blobs/ and lists them. A file that cannot be resolved is skipped.
func ExportHelperFiles(home, spoolDir string, a exportArgs) ([]exportedFile, error) {
	if !outboxTaskRe.MatchString(a.Task) {
		return nil, errors.New("export_files: invalid task id")
	}
	if a.WorkDir != "" {
		wd := filepath.Clean(a.WorkDir)
		if !filepath.IsAbs(wd) || filepath.Dir(wd) != projectsRootFor(home) || !slugRe.MatchString(filepath.Base(wd)) {
			return nil, errors.New("export_files: work_dir is not a project directory")
		}
		a.WorkDir = wd
	}
	if a.Max <= 0 || a.Max > maxAgentUploadBytes {
		a.Max = maxAgentUploadBytes
	}
	if a.Total <= 0 || a.Total > maxTaskUploadBytes {
		a.Total = maxTaskUploadBytes
	}
	if !chatDirRe.MatchString(a.Thread) {
		a.Thread = ""
	}
	h := &Handler{Home: home}
	sc := h.uploadScopeAt(a.WorkDir, a.Thread)
	if a.Since > 0 {
		sc.notBefore = time.UnixMilli(a.Since)
	}
	blobs := spool.BlobsDir(spoolDir)
	var out []exportedFile
	var used int64
	skip := func(p string, err error) {
		if len(p) > maxSkipPath {
			if p = baseName(p); len(p) > maxSkipPath {
				p = p[:maxSkipPath]
			}
		}
		out = append(out, exportedFile{Path: p, Skip: truncate(err.Error(), 120)})
	}
	for i, p := range a.Paths {
		if i >= maxAgentUploadFiles {
			break
		}
		if len(p) > maxExportPath {
			skip(p, errors.New("path too long"))
			continue
		}
		real, f, err := h.resolveAgentFile(p, a.WorkDir, sc, a.Max)
		if err != nil {
			skip(p, err)
			continue
		}
		name, size, err := copyToBlob(blobs, f, a.Max)
		f.Close()
		if err != nil {
			skip(p, err)
			continue
		}
		if used+size > a.Total {
			_ = os.Remove(filepath.Join(blobs, name))
			skip(p, errors.New("the task's upload budget is used up"))
			break
		}
		used += size
		if len(real) > maxExportPath {
			real = ""
		}
		out = append(out, exportedFile{Path: p, Real: real, Blob: name, Size: size})
	}
	return out, nil
}

// copyToBlob copies f into blobs/helper-<random> (mode 0640: the link's group reads it).
func copyToBlob(blobs string, f *os.File, max int64) (string, int64, error) {
	tmp, err := os.CreateTemp(blobs, ".helper-*.part")
	if err != nil {
		return "", 0, err
	}
	n, err := io.Copy(tmp, io.LimitReader(f, max+1))
	if err == nil && (n == 0 || n > max) {
		err = errors.New("empty or too large")
	}
	if err == nil {
		err = tmp.Chmod(0o640) // by fd; the apply unit runs with UMask=0077
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	name := helperBlobPrefix + randHex(16)
	if err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(blobs, name))
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return "", 0, err
	}
	return name, n, nil
}

// ExportFiles implements helperFileExporter (link side).
func (s *SpoolStore) ExportFiles(ctx context.Context, a exportArgs) ([]exportedFile, error) {
	s.sweepHelperBlobs()
	args, err := json.Marshal(a)
	if err != nil {
		return nil, err
	}
	data, err := s.Spool.DoResult(ctx, spool.Job{Op: spool.OpExportFiles, Args: args}, exportJobTimeout)
	if err != nil {
		return nil, err
	}
	var out []exportedFile
	if len(data) > 0 {
		if err := json.Unmarshal(data, &out); err != nil {
			return nil, errors.New("export_files returned an invalid reply")
		}
	}
	return out, nil
}

// helperBlobPath is the path of an exported helper blob ("" for a name that is not one).
func (s *SpoolStore) helperBlobPath(name string) string {
	if !strings.HasPrefix(name, helperBlobPrefix) {
		return ""
	}
	p, err := spool.BlobPath(s.Spool.Dir, name)
	if err != nil {
		return ""
	}
	return p
}

// OpenExported opens an exported blob read-only: no symlink, no FIFO, a regular file only.
func (s *SpoolStore) OpenExported(name string) (*os.File, error) {
	p := s.helperBlobPath(name)
	if p == "" {
		return nil, errors.New("invalid exported file name")
	}
	f, err := os.OpenFile(p, os.O_RDONLY|openReadFlags, 0)
	if err != nil {
		return nil, err
	}
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("exported file is not a regular file")
	}
	return f, nil
}

// RemoveExported deletes an exported blob.
func (s *SpoolStore) RemoveExported(name string) {
	if p := s.helperBlobPath(name); p != "" {
		_ = os.Remove(p)
	}
}

// sweepHelperBlobs removes exported blobs older than an hour (an upload that never finished).
func (s *SpoolStore) sweepHelperBlobs() {
	dir := spool.BlobsDir(s.Spool.Dir)
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-time.Hour)
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), helperBlobPrefix) && !strings.HasPrefix(e.Name(), ".helper-") {
			continue
		}
		if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() && fi.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}
