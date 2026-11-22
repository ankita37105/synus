package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

const (
	maxProjectName = 80
	maxSlugLen     = 48
)

// slugify makes a filesystem-safe project slug: lowercase ASCII letters,
// digits and single hyphens, at most 48 characters, never empty.
func slugify(name string) string {
	var b strings.Builder
	dash := true // swallow leading separators
	for _, r := range strings.ToLower(name) {
		switch {
		case r < unicode.MaxASCII && (unicode.IsLower(r) || unicode.IsDigit(r)):
			b.WriteRune(r)
			dash = false
		case !dash:
			b.WriteByte('-')
			dash = true
		}
	}
	s := strings.Trim(b.String(), "-")
	if len(s) > maxSlugLen {
		s = strings.Trim(s[:maxSlugLen], "-")
	}
	if s == "" {
		s = "project"
	}
	return s
}

func validProjectName(name string) bool {
	if name == "" || utf8.RuneCountInString(name) > maxProjectName {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// parseNodeField reads a project's node_id: absent -> present=false; null, "" or
// "auto" -> "" (Auto); otherwise the node id.
func parseNodeField(raw json.RawMessage) (id string, present bool, ok bool) {
	if raw == nil {
		return "", false, true
	}
	if string(raw) == "null" {
		return "", true, true
	}
	var s string
	if json.Unmarshal(raw, &s) != nil || len(s) > maxNodeIDLen {
		return "", true, false
	}
	s = strings.TrimSpace(s)
	if s == "auto" {
		s = ""
	}
	return s, true, true
}

// parseMaxParallel reads max_parallel: absent -> nil; an integer 1..32 -> the
// value; anything else -> ok=false.
func parseMaxParallel(raw json.RawMessage) (n *int, ok bool) {
	if raw == nil {
		return nil, true
	}
	var v int
	if json.Unmarshal(raw, &v) != nil || v < contracts.ProjectMaxParallelMin || v > contracts.ProjectMaxParallelMax {
		return nil, false
	}
	return &v, true
}

func (s *server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	ps, err := s.deps.Store.ListProjects(r.Context(), userIDFrom(r.Context()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load projects")
		return
	}
	out := make([]wire.Project, 0, len(ps))
	for _, p := range ps {
		out = append(out, wire.ProjectOf(p))
	}
	writeJSON(w, http.StatusOK, map[string]any{"projects": out})
}

func (s *server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	var in struct {
		Name        string          `json:"name"`
		NodeID      json.RawMessage `json:"node_id"`
		MaxParallel json.RawMessage `json:"max_parallel"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	name := strings.TrimSpace(in.Name)
	if !validProjectName(name) {
		writeErrCode(w, http.StatusBadRequest, "invalid_name", "name must be 1-80 characters")
		return
	}
	nodeID, _, ok := parseNodeField(in.NodeID)
	if !ok {
		writeErrCode(w, http.StatusBadRequest, "invalid_node_id", "node_id must be a server id, \"auto\" or null")
		return
	}
	maxPar, ok := parseMaxParallel(in.MaxParallel)
	if !ok {
		writeErrCode(w, http.StatusBadRequest, "invalid_max_parallel", "max_parallel must be a whole number from 1 to 32")
		return
	}
	mp := contracts.ProjectMaxParallelDefault
	if maxPar != nil {
		mp = *maxPar
	}
	if nodeID != "" && !s.ownsNode(w, r, userID, nodeID) {
		return
	}
	base := slugify(name)
	for i := 1; i <= 50; i++ {
		slug := base
		if i > 40 { // pathological: fall back to a random suffix
			slug = suffixSlug(base, "-"+randomHex(3))
		} else if i > 1 {
			slug = suffixSlug(base, "-"+strconv.Itoa(i))
		}
		p, err := s.deps.Store.CreateProject(r.Context(), contracts.Project{
			ID: randomHex(16), UserID: userID, Name: name, Slug: slug, NodeID: nodeID, Status: contracts.ProjectActive,
			MaxParallel: mp,
		})
		if errors.Is(err, contracts.ErrConflict) {
			continue
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not create project")
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"project": wire.ProjectOf(p)})
		return
	}
	writeErr(w, http.StatusInternalServerError, "could not create project")
}

// suffixSlug appends suffix, trimming base so the result stays within maxSlugLen.
func suffixSlug(base, suffix string) string {
	if len(base)+len(suffix) > maxSlugLen {
		base = strings.Trim(base[:maxSlugLen-len(suffix)], "-")
	}
	return base + suffix
}

// ownsNode answers 404 node_not_found unless the node belongs to the user.
func (s *server) ownsNode(w http.ResponseWriter, r *http.Request, userID, nodeID string) bool {
	if _, err := s.deps.Store.GetNode(r.Context(), userID, nodeID); err != nil {
		if errors.Is(err, contracts.ErrNotFound) {
			writeErrCode(w, http.StatusNotFound, "node_not_found", "no such server")
		} else {
			writeErr(w, http.StatusInternalServerError, "could not load server")
		}
		return false
	}
	return true
}

func (s *server) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	var in struct {
		Name        *string         `json:"name"`
		NodeID      json.RawMessage `json:"node_id"`
		Status      *string         `json:"status"`
		MaxParallel json.RawMessage `json:"max_parallel"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	var patch contracts.ProjectPatch
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if !validProjectName(name) {
			writeErrCode(w, http.StatusBadRequest, "invalid_name", "name must be 1-80 characters")
			return
		}
		patch.Name = &name
	}
	if in.Status != nil {
		if *in.Status != contracts.ProjectActive && *in.Status != contracts.ProjectArchived {
			writeErrCode(w, http.StatusBadRequest, "invalid_status", "status must be active or archived")
			return
		}
		patch.Status = in.Status
	}
	maxPar, ok := parseMaxParallel(in.MaxParallel)
	if !ok {
		writeErrCode(w, http.StatusBadRequest, "invalid_max_parallel", "max_parallel must be a whole number from 1 to 32")
		return
	}
	patch.MaxParallel = maxPar
	nodeID, present, ok := parseNodeField(in.NodeID)
	if !ok {
		writeErrCode(w, http.StatusBadRequest, "invalid_node_id", "node_id must be a server id, \"auto\" or null")
		return
	}
	// Existence first, so a missing project is 404 whatever else is wrong.
	if _, err := s.deps.Store.GetProject(r.Context(), userID, r.PathValue("id")); err != nil {
		s.projectErr(w, err)
		return
	}
	if present {
		if nodeID != "" && !s.ownsNode(w, r, userID, nodeID) {
			return
		}
		patch.NodeID = &nodeID
	}
	p, err := s.deps.Store.UpdateProject(r.Context(), userID, r.PathValue("id"), patch)
	if errors.Is(err, contracts.ErrProjectBusy) {
		writeErrCode(w, http.StatusConflict, "project_busy", "a task is running in this project; wait for it to finish before moving it")
		return
	}
	if err != nil {
		s.projectErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"project": wire.ProjectOf(p)})
}

func (s *server) projectErr(w http.ResponseWriter, err error) {
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "project_not_found", "no such project")
		return
	}
	writeErr(w, http.StatusInternalServerError, "could not load project")
}

func (s *server) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	id := r.PathValue("id")
	if _, err := s.deps.Store.GetProject(r.Context(), userID, id); err != nil {
		s.projectErr(w, err)
		return
	}
	// Tasks still waiting for the project lock would never start: stop them.
	// A running task keeps going (it is detached from the project).
	if s.orch != nil {
		s.stopQueuedOfProject(r.Context(), userID, id)
	}
	if err := s.deps.Store.DeleteProject(r.Context(), userID, id); err != nil {
		s.projectErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) stopQueuedOfProject(ctx context.Context, userID, projectID string) {
	// ListProjectTasks is capped, so go round until nothing is left (bounded; a
	// task that cannot be stopped is skipped and DeleteProject sweeps the rest).
	for round := 0; round < 20; round++ {
		queued, err := s.deps.Store.ListProjectTasks(ctx, userID, projectID, contracts.TaskQueued)
		if err != nil || len(queued) == 0 {
			return
		}
		stopped := 0
		for _, t := range queued {
			if _, err := s.orch.StopQueued(ctx, userID, t); err == nil {
				stopped++
			}
		}
		if stopped == 0 {
			return
		}
	}
}
