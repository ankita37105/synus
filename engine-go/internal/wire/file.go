package wire

import "github.com/synus/hub/internal/files"

// KindFile is the sync event kind the hub agent emits when it creates a file:
// {task_id, file}.
const KindFile = "file"

// File is the contract `file` object (docs/SYNUS-API.md "Files").
type File struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Mime      string `json:"mime"`
	Size      int64  `json:"size"`
	CreatedAt int64  `json:"created_at"`
	TaskID    string `json:"task_id,omitempty"`
	ThreadID  string `json:"thread_id,omitempty"`
}

// FileOf converts a stored file's metadata.
func FileOf(f files.File) File {
	return File{ID: f.ID, Name: f.Name, Mime: f.Mime, Size: f.Size, CreatedAt: f.CreatedAt.Unix(), TaskID: f.TaskID, ThreadID: f.ThreadID}
}
