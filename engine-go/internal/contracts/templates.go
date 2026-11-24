package contracts

import (
	"context"
	"time"
)

// Bot templates (Phase 5 of the bot-first plan; format in
// docs/specs/BOT-TEMPLATES.md). A template is a bot packaged as an open JSON
// manifest ("synus.bot/v1"): instructions, look, playbook memories, skill
// slugs, connector catalog ids and suggested routines. Never secrets, chat
// history, files, server ids or vault references.
//
// TemplateStore is OPTIONAL: it is not embedded in Store, so existing fakes
// need no change. Callers type-assert:
//
//	ts, ok := st.(contracts.TemplateStore)
//
// Both the SQLite store and the Postgres store implement it (migration 032).

// TemplateFormat is the manifest format id.
const TemplateFormat = "synus.bot/v1"

// Template install sources (TemplateInstall.Source).
const (
	TemplateSourceGallery = "gallery" // a built-in starter (bot-templates/)
	TemplateSourceLink    = "link"    // an unlisted share link (/t/{link})
	TemplateSourceFile    = "file"    // an uploaded manifest file
	TemplateSourceChat    = "chat"    // the "New bot" interview
)

// SavedTemplate is a template the user exported from one of their bots. The
// manifest is stored as the exact JSON that is shared (already scanned).
type SavedTemplate struct {
	ID       string
	UserID   string
	BotID    string // the bot it was exported from ("" if that bot is gone)
	Name     string
	Manifest []byte // JSON, format synus.bot/v1
	// LinkID is the unlisted share id ("" = not shared). Revoking clears it; a
	// new link gets a new id, so an old link never comes back.
	LinkID        string
	LinkCreatedAt *time.Time
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// TemplateInstall records one install (a bot created from a template).
type TemplateInstall struct {
	ID          string
	UserID      string
	BotID       string // the bot that was created
	Source      string // TemplateSource*
	Ref         string // gallery slug, link id, or "" for a file / chat
	Name        string // template name at install time
	Skills      []string
	Connectors  []string // catalog ids the template asked for
	Routines    []byte   // JSON array of the suggested routines (as in the manifest)
	CreatedAt   time.Time
}

// TemplateStore persists saved templates, their share links and installs.
// Every method is owner scoped (another user's id behaves as ErrNotFound)
// except TemplateByLink, which is the public read used by /t/{link}.
type TemplateStore interface {
	// CreateTemplate fills ID and timestamps. LinkID is ignored (use SetTemplateLink).
	CreateTemplate(ctx context.Context, t SavedTemplate) (SavedTemplate, error)
	GetTemplate(ctx context.Context, userID, id string) (SavedTemplate, error) // ErrNotFound
	// ListTemplates returns the user's templates, newest first.
	ListTemplates(ctx context.Context, userID string) ([]SavedTemplate, error)
	// UpdateTemplateManifest replaces Name and Manifest (re-export).
	UpdateTemplateManifest(ctx context.Context, userID, id, name string, manifest []byte) (SavedTemplate, error)
	DeleteTemplate(ctx context.Context, userID, id string) error // ErrNotFound
	// SetTemplateLink sets the share link id (LinkCreatedAt = now) or, with
	// linkID == "", revokes it. ErrConflict if linkID is already used by
	// another template.
	SetTemplateLink(ctx context.Context, userID, id, linkID string) (SavedTemplate, error)
	// TemplateByLink is the public lookup; ErrNotFound for "" or a revoked id.
	TemplateByLink(ctx context.Context, linkID string) (SavedTemplate, error)

	// AddTemplateInstall fills ID and CreatedAt.
	AddTemplateInstall(ctx context.Context, in TemplateInstall) (TemplateInstall, error)
	// ListTemplateInstalls returns the user's installs, newest first; botID
	// "" = every bot.
	ListTemplateInstalls(ctx context.Context, userID, botID string) ([]TemplateInstall, error)
}
