package templates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/synus/hub/internal/contracts"
)

// Setup packs: the open "synus.pack/v1" format. A pack is a name, a
// description, some bot folders and a list of bot templates, each placed in
// a folder. A template is either an inline synus.bot/v1 object ("bot") or the
// id of a built-in starter ("template"). Installing a pack creates the
// folders and every bot; every routine is created DISABLED. Spec:
// docs/specs/BOT-TEMPLATES.md ("Setup packs").

// PackFormat is the pack format id.
const PackFormat = "synus.pack/v1"

// Pack limits.
const (
	MaxPackFileBytes   = 1 << 20
	MaxPackName        = 40
	MaxPackDescription = 280
	MaxPackFolders     = 8
	MaxPackBots        = 12
	MaxFolderName      = 40 // same as bot folders
)

// PackFolder is a folder the pack creates (or reuses by name).
type PackFolder struct {
	Name string `json:"name"`
}

// PackBot places one bot template in a folder. Exactly one of Template (a
// gallery starter id) and Bot (an inline manifest) is set in a source file.
// A resolved pack (Resolve) has Bot filled for both kinds; Template is kept
// so the review can say where the bot came from.
type PackBot struct {
	Folder   string    `json:"folder,omitempty"` // a folder name from Folders; "" = Unassigned
	Template string    `json:"template,omitempty"`
	Bot      *Manifest `json:"bot,omitempty"`
}

// Pack is a synus.pack/v1 setup pack.
type Pack struct {
	Format      string       `json:"format"`
	Slug        string       `json:"slug,omitempty"`
	Name        string       `json:"name"`
	Description string       `json:"description,omitempty"`
	Author      string       `json:"author,omitempty"`
	Folders     []PackFolder `json:"folders"`
	Bots        []PackBot    `json:"bots"`
}

// ParsePack decodes and normalises a pack from JSON (unknown fields ignored).
func ParsePack(b []byte) (Pack, error) {
	if len(b) > MaxPackFileBytes {
		return Pack{}, invalid("file is larger than %d KB", MaxPackFileBytes>>10)
	}
	var p Pack
	if err := json.Unmarshal(b, &p); err != nil {
		return Pack{}, invalid("not a JSON setup pack: %v", err)
	}
	if err := p.Normalize(); err != nil {
		return Pack{}, err
	}
	return p, nil
}

// JSON encodes the pack (indented, stable field order).
func (p Pack) JSON() []byte {
	b, _ := json.MarshalIndent(p, "", "  ")
	return b
}

// Normalize trims fields, fills defaults and checks every limit, including
// the inline bots (see Manifest.Normalize) and the gallery ids.
func (p *Pack) Normalize() error {
	p.Format = strings.TrimSpace(p.Format)
	if p.Format != PackFormat {
		return invalid("format must be %q", PackFormat)
	}
	p.Slug = strings.ToLower(strings.TrimSpace(p.Slug))
	if p.Slug != "" && (len(p.Slug) > maxSlug || !slugRe.MatchString(p.Slug)) {
		return invalid("slug must be lowercase letters, digits and dashes (max %d)", maxSlug)
	}
	p.Name = oneLine(p.Name)
	if p.Name == "" || runes(p.Name) > MaxPackName {
		return invalid("name must be 1 to %d characters", MaxPackName)
	}
	p.Description = oneLine(p.Description)
	if runes(p.Description) > MaxPackDescription {
		return invalid("description must be at most %d characters", MaxPackDescription)
	}
	p.Author = oneLine(p.Author)
	if runes(p.Author) > MaxAuthor {
		return invalid("author must be at most %d characters", MaxAuthor)
	}
	if len(p.Folders) > MaxPackFolders {
		return invalid("at most %d folders", MaxPackFolders)
	}
	folders := make([]PackFolder, 0, len(p.Folders))
	seen := map[string]bool{}
	for i, f := range p.Folders {
		f.Name = oneLine(f.Name)
		if f.Name == "" || runes(f.Name) > MaxFolderName {
			return invalid("folders[%d]: name must be 1 to %d characters", i, MaxFolderName)
		}
		k := strings.ToLower(f.Name)
		if seen[k] {
			return invalid("folders[%d]: %q is listed twice", i, f.Name)
		}
		seen[k] = true
		folders = append(folders, f)
	}
	p.Folders = folders
	if len(p.Bots) == 0 || len(p.Bots) > MaxPackBots {
		return invalid("a pack needs 1 to %d bots", MaxPackBots)
	}
	for i := range p.Bots {
		b := &p.Bots[i]
		b.Folder = oneLine(b.Folder)
		b.Template = strings.ToLower(strings.TrimSpace(b.Template))
		if (b.Template == "") == (b.Bot == nil) {
			return invalid("bots[%d]: give exactly one of template and bot", i)
		}
		if b.Folder != "" {
			found := ""
			for _, f := range p.Folders {
				if strings.EqualFold(f.Name, b.Folder) {
					found = f.Name
				}
			}
			if found == "" {
				return invalid("bots[%d]: folder %q is not in the pack's folders", i, b.Folder)
			}
			b.Folder = found
		}
		if b.Template != "" {
			if _, ok := GalleryTemplate(b.Template); !ok {
				return invalid("bots[%d]: %q is not a starter template on this hub", i, b.Template)
			}
			continue
		}
		if err := b.Bot.Normalize(); err != nil {
			return fmt.Errorf("bots[%d]: %w", i, err)
		}
	}
	return nil
}

// Resolve returns a copy of p where every gallery reference carries its
// manifest in Bot. p must be normalised.
func (p Pack) Resolve() (Pack, error) {
	out := p
	out.Folders = append([]PackFolder{}, p.Folders...)
	out.Bots = make([]PackBot, len(p.Bots))
	for i, b := range p.Bots {
		if b.Bot != nil {
			m := b.Bot.clone()
			b.Bot = &m
		} else {
			m, ok := GalleryTemplate(b.Template)
			if !ok {
				return Pack{}, invalid("bots[%d]: %q is not a starter template on this hub", i, b.Template)
			}
			b.Bot = &m
		}
		out.Bots[i] = b
	}
	return out, nil
}

// ---- review ----

// PackFolderInfo is one folder the pack would create or reuse.
type PackFolderInfo struct {
	Name   string `json:"name"`
	Exists bool   `json:"exists"` // a folder with this name is already there and is reused
}

// PackBotReview is the review of one bot in a pack.
type PackBotReview struct {
	Folder   string `json:"folder"`
	Template string `json:"template,omitempty"` // gallery id when it came from the gallery
	Review
}

// PackReview is what the pack install review shows (nothing is created).
type PackReview struct {
	Pack       Pack             `json:"pack"`
	Source     string           `json:"source"`
	Folders    []PackFolderInfo `json:"folders"`
	Bots       []PackBotReview  `json:"bots"`
	Connectors []ConnectorInfo  `json:"connectors"` // every connector the bots ask for, once each
	Routines   int              `json:"routines"`   // how many routines would be added (all disabled)
	Stripped   []Finding        `json:"stripped"`
	Warnings   []string         `json:"warnings"`
}

// ReviewPack resolves, normalises and scans every bot of an incoming pack
// (redacting anything secret or personal) and lists what an install would
// create. Nothing is created.
func (s *Service) ReviewPack(ctx context.Context, userID string, p Pack, source string) (PackReview, error) {
	if err := p.Normalize(); err != nil {
		return PackReview{}, err
	}
	p, err := p.Resolve()
	if err != nil {
		return PackReview{}, err
	}
	rv := PackReview{Source: source, Folders: []PackFolderInfo{}, Bots: []PackBotReview{}, Connectors: []ConnectorInfo{}, Stripped: []Finding{}, Warnings: []string{}}
	existing := map[string]bool{}
	if len(p.Folders) > 0 {
		fs, err := s.Bots.ListBotFolders(ctx, userID)
		if err != nil {
			return PackReview{}, err
		}
		for _, f := range fs {
			existing[strings.ToLower(f.Name)] = true
		}
	}
	for _, f := range p.Folders {
		rv.Folders = append(rv.Folders, PackFolderInfo{Name: f.Name, Exists: existing[strings.ToLower(f.Name)]})
	}
	seenConn := map[string]bool{}
	for i := range p.Bots {
		r, err := s.Review(ctx, userID, *p.Bots[i].Bot, source)
		if err != nil {
			return PackReview{}, fmt.Errorf("bots[%d]: %w", i, err)
		}
		p.Bots[i].Bot = &r.Manifest
		rv.Bots = append(rv.Bots, PackBotReview{Folder: p.Bots[i].Folder, Template: p.Bots[i].Template, Review: r})
		rv.Stripped = append(rv.Stripped, r.Stripped...)
		rv.Routines += len(r.Manifest.Routines)
		for _, c := range r.Connectors {
			if !seenConn[c.ID] {
				seenConn[c.ID] = true
				rv.Connectors = append(rv.Connectors, c)
			}
		}
		for _, w := range r.Warnings {
			rv.Warnings = appendOnce(rv.Warnings, w)
		}
	}
	rv.Pack = p
	return rv, nil
}

// ---- install ----

// PackFolderResult is one folder after install.
type PackFolderResult struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Created bool   `json:"created"` // false: a folder with this name was reused
}

// PackBotResult is one created bot.
type PackBotResult struct {
	Folder   string `json:"folder"`
	FolderID string `json:"folder_id"`
	InstallResult
}

// PackInstallResult is what InstallPack created. It is filled even when
// InstallPack fails, so the caller can report which bots exist.
type PackInstallResult struct {
	Pack              Pack               `json:"pack"`
	Folders           []PackFolderResult `json:"folders"`
	Bots              []PackBotResult    `json:"bots"`
	MissingConnectors []ConnectorInfo    `json:"missing_connectors"`
	Warnings          []string           `json:"warnings"`
}

// PackInstallError is returned by InstallPack when it stopped part way.
// Failed names the bot (by its position in the pack) that did not install;
// everything before it was created and is listed in the result.
type PackInstallError struct {
	Index int
	Name  string
	Err   error
}

func (e *PackInstallError) Error() string {
	return fmt.Sprintf("could not add %q (%d of the pack): %v", e.Name, e.Index+1, e.Err)
}
func (e *PackInstallError) Unwrap() error { return e.Err }

// InstallPack creates the pack's folders (a folder with the same name is
// reused) and every bot in them, each with its routines DISABLED. It reviews
// and scans the whole pack first, so an invalid or secret-bearing bot stops
// the install before anything is created. After that it is not
// transactional: when a bot fails it stops and returns a *PackInstallError
// with the result so far (bots already created are kept, never half-made).
func (s *Service) InstallPack(ctx context.Context, userID string, p Pack, source string) (PackInstallResult, error) {
	rv, err := s.ReviewPack(ctx, userID, p, source)
	if err != nil {
		return PackInstallResult{}, err
	}
	res := PackInstallResult{Pack: rv.Pack, Folders: []PackFolderResult{}, Bots: []PackBotResult{}, MissingConnectors: []ConnectorInfo{}, Warnings: rv.Warnings}
	ids := map[string]string{} // lower-case folder name -> id
	if len(rv.Pack.Folders) > 0 {
		fs, err := s.Bots.ListBotFolders(ctx, userID)
		if err != nil {
			return res, err
		}
		for _, f := range fs {
			ids[strings.ToLower(f.Name)] = f.ID
		}
		n := len(fs)
		for _, pf := range rv.Pack.Folders {
			k := strings.ToLower(pf.Name)
			if id, ok := ids[k]; ok {
				res.Folders = append(res.Folders, PackFolderResult{ID: id, Name: pf.Name})
				continue
			}
			f, err := s.Bots.SaveBotFolder(ctx, contracts.BotFolder{UserID: userID, Name: pf.Name, Sort: n})
			if err != nil {
				return res, fmt.Errorf("creating folder %q: %w", pf.Name, err)
			}
			n++
			ids[k] = f.ID
			res.Folders = append(res.Folders, PackFolderResult{ID: f.ID, Name: pf.Name, Created: true})
		}
	}
	seenConn := map[string]bool{}
	for i, pb := range rv.Pack.Bots {
		src, ref := contracts.TemplateSourceFile, ""
		if pb.Template != "" {
			src, ref = contracts.TemplateSourceGallery, pb.Template
		}
		folderID := ""
		if pb.Folder != "" {
			folderID = ids[strings.ToLower(pb.Folder)]
		}
		ir, err := s.install(ctx, userID, *pb.Bot, src, ref, "", folderID)
		if ir.Bot.ID != "" {
			// The bot exists even when its memories or routines failed:
			// list it so the caller shows it.
			res.Bots = append(res.Bots, PackBotResult{Folder: pb.Folder, FolderID: folderID, InstallResult: ir})
		}
		if err != nil {
			return res, &PackInstallError{Index: i, Name: pb.Bot.Name, Err: err}
		}
		for _, c := range ir.MissingConnectors {
			if !seenConn[c.ID] {
				seenConn[c.ID] = true
				res.MissingConnectors = append(res.MissingConnectors, c)
			}
		}
	}
	return res, nil
}

// ---- export ----

// ExportFolder packages the (not archived) bots of a folder as an inline
// pack. Every bot goes through the same builder and secret scan as a
// single-bot export: a hard secret anywhere refuses the whole export with a
// *SecretError. Nothing is saved. Server ids and names are scrubbed.
func (s *Service) ExportFolder(ctx context.Context, userID, folderID string) (Pack, []Finding, error) {
	fs, err := s.Bots.ListBotFolders(ctx, userID)
	if err != nil {
		return Pack{}, nil, err
	}
	var folder *contracts.BotFolder
	for i := range fs {
		if fs[i].ID == folderID {
			folder = &fs[i]
		}
	}
	if folder == nil {
		return Pack{}, nil, contracts.ErrNotFound
	}
	all, err := s.Bots.ListBots(ctx, userID, false)
	if err != nil {
		return Pack{}, nil, err
	}
	p := Pack{
		Format:  PackFormat,
		Slug:    Slugify(folder.Name),
		Name:    folder.Name,
		Folders: []PackFolder{{Name: folder.Name}},
		Bots:    []PackBot{},
	}
	var so ScanOptions
	if s.Servers != nil {
		so.ServerIDs, so.ServerNames = s.Servers(ctx, userID)
	}
	var stripped []Finding
	for _, b := range all {
		if b.FolderID != folder.ID {
			continue
		}
		if len(p.Bots) == MaxPackBots {
			return Pack{}, nil, invalid("a pack holds at most %d bots; move some out of the folder first", MaxPackBots)
		}
		m, err := s.build(ctx, userID, b, ExportOptions{})
		if err != nil {
			return Pack{}, nil, fmt.Errorf("%s: %w", b.Name, err)
		}
		bso := so
		if b.NodeID != "" && b.NodeID != "cloud" {
			bso.ServerIDs = append(append([]string{}, so.ServerIDs...), b.NodeID)
		}
		fnd := Scan(&m, bso)
		if HasHard(fnd) {
			return Pack{}, nil, &SecretError{Findings: OnlyHard(fnd)}
		}
		stripped = append(stripped, fnd...)
		p.Bots = append(p.Bots, PackBot{Folder: folder.Name, Bot: &m})
	}
	if len(p.Bots) == 0 {
		return Pack{}, nil, invalid("the folder has no bots to export")
	}
	if err := p.Normalize(); err != nil {
		return Pack{}, nil, err
	}
	return p, stripped, nil
}

// ErrNoPack is returned for an unknown gallery pack id.
var ErrNoPack = errors.New("templates: no such setup pack")
