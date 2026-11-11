// Package files stores the user's uploaded and agent-generated files: Postgres
// bytea when the hub runs on Postgres, plain files under a data directory
// otherwise. Every operation is scoped by user id (tenant isolation).
package files

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Limits from docs/SYNUS-API.md "Files".
const (
	MaxFileBytes = 20 << 20
	MaxUserBytes = 500 << 20
	maxNameRunes = 200
)

var (
	ErrNotFound = errors.New("files: not found")
	ErrTooLarge = errors.New("files: file exceeds the 20 MB limit")
	ErrQuota    = errors.New("files: storage quota of 500 MB exceeded")
)

// File is the metadata of a stored file.
type File struct {
	ID        string
	UserID    string
	Name      string
	Mime      string
	Size      int64
	CreatedAt time.Time
	TaskID    string
	ThreadID  string
}

// Store persists files. Put assigns ID/CreatedAt/Size, sanitises the name and
// enforces the per-file and per-user limits.
type Store interface {
	Put(ctx context.Context, f File, data []byte) (File, error)
	Get(ctx context.Context, userID, id string) (File, []byte, error)
	List(ctx context.Context, userID, threadID string) ([]File, error)
	Delete(ctx context.Context, userID, id string) error
	// DeleteUser removes every file the user owns (account deletion). A user
	// with no files is not an error.
	DeleteUser(ctx context.Context, userID string) error
}

// NewID returns a random file id.
func NewID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic("files: crypto/rand failed: " + err.Error())
	}
	return hex.EncodeToString(b)
}

var idPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ValidID reports whether s is a syntactically valid file or user id (also what
// keeps ids safe to use as path elements).
func ValidID(s string) bool { return idPattern.MatchString(s) }

// SanitizeName reduces a client-supplied file name to a safe display name: no
// directories, no control characters, at most 200 runes.
func SanitizeName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		switch {
		case r == utf8.RuneError, unicode.IsControl(r), r == '"', r == '<', r == '>', r == ':', r == '|', r == '?', r == '*':
			return '_'
		}
		return r
	}, name)
	name = strings.Trim(strings.TrimSpace(name), ".")
	if r := []rune(name); len(r) > maxNameRunes {
		name = string(r[:maxNameRunes])
	}
	if name == "" {
		name = "file"
	}
	return name
}

func prepare(f File, size int) (File, error) {
	if size > MaxFileBytes {
		return File{}, ErrTooLarge
	}
	if !ValidID(f.UserID) {
		return File{}, errors.New("files: invalid user id")
	}
	f.ID = NewID()
	f.Name = SanitizeName(f.Name)
	f.Size = int64(size)
	f.CreatedAt = time.Now().UTC()
	if strings.TrimSpace(f.Mime) == "" {
		f.Mime = "application/octet-stream"
	}
	return f, nil
}
