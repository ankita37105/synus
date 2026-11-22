package link

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/synus/link/internal/spool"
	"github.com/synus/link/internal/update"
	"github.com/synus/link/internal/vault"
)

// Store applies decrypted secrets and config to the agent home.
type Store interface {
	PutModel(ctx context.Context, id, label string, meta vault.ModelMeta, apiKey string) error
	PutEnv(ctx context.Context, id, label string, meta vault.EnvMeta, c vault.EnvCreds) error
	Delete(ctx context.Context, id string) error
	WipeAll(ctx context.Context) error
	ApplyConfig(ctx context.Context, d PushConfigData) error
	// EnsureProject creates ~/synus/projects/<slug>/ in the agent user's home.
	EnsureProject(ctx context.Context, slug string) error
	// SweepTaskProviders removes per-task "tk_" provider entries whose task id is not in keep.
	SweepTaskProviders(ctx context.Context, keep []string) error
}

// DirectStore writes the agent home in-process (development, tests, and the apply side).
type DirectStore struct {
	// ProjectsRoot overrides ~/synus/projects (tests).
	ProjectsRoot string
	Vault        *vault.Vault
	Home         string
}

// PutModel implements Store.
func (s *DirectStore) PutModel(_ context.Context, id, label string, meta vault.ModelMeta, apiKey string) error {
	return s.Vault.PutModel(id, label, meta, apiKey)
}

// PutEnv implements Store.
func (s *DirectStore) PutEnv(_ context.Context, id, label string, meta vault.EnvMeta, c vault.EnvCreds) error {
	return s.Vault.PutEnv(id, label, meta, c)
}

// Delete implements Store.
func (s *DirectStore) Delete(_ context.Context, id string) error { return s.Vault.Delete(id) }

// WipeAll implements Store.
func (s *DirectStore) WipeAll(context.Context) error { return s.Vault.WipeAll() }

// ApplyConfig implements Store.
func (s *DirectStore) ApplyConfig(_ context.Context, d PushConfigData) error {
	return ApplyConfig(s.Home, d)
}

// SpoolStore hands every change to the apply side (agent user) through the spool.
type SpoolStore struct {
	Spool *spool.Client
	// Timeout per job; long because jobs queue behind a running bundle install.
	Timeout time.Duration
}

func (s *SpoolStore) do(ctx context.Context, j spool.Job) error {
	t := s.Timeout
	if t <= 0 {
		t = 45 * time.Minute
	}
	return s.Spool.Do(ctx, j, t)
}

// PutModel implements Store.
func (s *SpoolStore) PutModel(ctx context.Context, id, label string, meta vault.ModelMeta, apiKey string) error {
	return s.do(ctx, spool.Job{Op: spool.OpPutModel, SecretID: id, Label: label, Model: &meta, APIKey: apiKey})
}

// PutEnv implements Store.
func (s *SpoolStore) PutEnv(ctx context.Context, id, label string, meta vault.EnvMeta, c vault.EnvCreds) error {
	return s.do(ctx, spool.Job{Op: spool.OpPutEnv, SecretID: id, Label: label, EnvMeta: &meta, Creds: &c})
}

// Delete implements Store.
func (s *SpoolStore) Delete(ctx context.Context, id string) error {
	return s.do(ctx, spool.Job{Op: spool.OpDeleteSecret, SecretID: id})
}

// WipeAll implements Store.
func (s *SpoolStore) WipeAll(ctx context.Context) error {
	return s.do(ctx, spool.Job{Op: spool.OpWipeAll})
}

// ApplyConfig implements Store.
func (s *SpoolStore) ApplyConfig(ctx context.Context, d PushConfigData) error {
	raw, err := json.Marshal(d)
	if err != nil {
		return err
	}
	return s.do(ctx, spool.Job{Op: spool.OpApplyConfig, Config: raw})
}

// ApplyJob executes one spool job inside the agent home. It runs in `synus-link apply`
// as the agent user, so it has exactly the agent's own permissions there.
func ApplyJob(ctx context.Context, home, spoolDir string, j spool.Job) spool.Result {
	if res, ok := applyAdminJob(home, j); ok { // admin.go: agent config and platform tokens
		return res
	}
	if j.Op == spool.OpExportFiles { // helperexport.go: helper files for upload
		var a exportArgs
		if err := json.Unmarshal(j.Args, &a); err != nil {
			return spool.Result{Error: "invalid export_files payload"}
		}
		out, err := ExportHelperFiles(home, spoolDir, a)
		if err != nil {
			return spool.Result{Error: err.Error()}
		}
		data, _ := json.Marshal(out)
		return spool.Result{OK: true, Data: data}
	}
	err := applyJob(ctx, home, spoolDir, j)
	if err != nil {
		return spool.Result{Error: err.Error()}
	}
	return spool.Result{OK: true}
}

func applyJob(ctx context.Context, home, spoolDir string, j spool.Job) error {
	ds := &DirectStore{Vault: &vault.Vault{Home: home}, Home: home}
	osenv := &update.OSEnv{Home: home}
	switch j.Op {
	case spool.OpPutModel:
		if j.Model == nil {
			return errors.New("put_model without model meta")
		}
		return ds.PutModel(ctx, j.SecretID, j.Label, *j.Model, j.APIKey)
	case spool.OpPutEnv:
		if j.EnvMeta == nil || j.Creds == nil {
			return errors.New("put_env without meta or creds")
		}
		return ds.PutEnv(ctx, j.SecretID, j.Label, *j.EnvMeta, *j.Creds)
	case spool.OpDeleteSecret:
		return ds.Delete(ctx, j.SecretID)
	case spool.OpWipeAll:
		return ds.WipeAll(ctx)
	case spool.OpApplyConfig:
		var d PushConfigData
		if err := json.Unmarshal(j.Config, &d); err != nil {
			return errors.New("invalid config payload")
		}
		return ds.ApplyConfig(ctx, d)
	case spool.OpExtract:
		p, err := spool.BlobPath(spoolDir, j.Blob)
		if err != nil {
			return err
		}
		if fi, err := os.Lstat(p); err != nil || !fi.Mode().IsRegular() {
			return errors.New("bundle blob missing or not a regular file")
		}
		return osenv.Extract(ctx, p, j.Version, j.SHA256)
	case spool.OpInstall:
		return osenv.Install(ctx, j.Version)
	case spool.OpActivate:
		return osenv.Activate(j.Version)
	case spool.OpEnsureProject:
		return ds.EnsureProject(ctx, j.Slug)
	case spool.OpSweepTaskProviders:
		var a struct {
			Keep []string `json:"keep"`
		}
		if err := json.Unmarshal(j.Args, &a); err != nil {
			return errors.New("invalid sweep payload")
		}
		return ds.SweepTaskProviders(ctx, a.Keep)
	case spool.OpRemoveVersion:
		return osenv.RemoveVersion(j.Version)
	case spool.OpFixOutbox:
		var a struct {
			Task string `json:"task"`
		}
		if err := json.Unmarshal(j.Args, &a); err != nil {
			return errors.New("invalid fix_outbox payload")
		}
		return FixOutboxGroup(os.Getenv("SYNUS_OUTBOX"), a.Task)
	}
	return fmt.Errorf("unknown apply op %q", j.Op)
}

// ProjectsDirEnv overrides where project directories are created (tests, unusual homes).
const ProjectsDirEnv = "SYNUS_PROJECTS_DIR"

// ensureProjectDir creates <projects root>/<slug>. It runs as the agent user, so the
// directory belongs to the agent. root "" means ~/synus/projects of the current user.
func ensureProjectDir(root, slug string) error {
	if !slugRe.MatchString(slug) {
		return errors.New("invalid project slug")
	}
	if root == "" {
		root = os.Getenv(ProjectsDirEnv)
	}
	if root == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		root = filepath.Join(h, "synus", "projects")
	}
	return os.MkdirAll(filepath.Join(root, slug), 0o750)
}

// EnsureProject implements Store.
func (s *DirectStore) EnsureProject(_ context.Context, slug string) error {
	return ensureProjectDir(s.ProjectsRoot, slug)
}

// EnsureProject implements Store.
func (s *SpoolStore) EnsureProject(ctx context.Context, slug string) error {
	return s.do(ctx, spool.Job{Op: spool.OpEnsureProject, Slug: slug})
}

// SweepTaskProviders implements Store.
func (s *DirectStore) SweepTaskProviders(_ context.Context, keep []string) error {
	m := make(map[string]bool, len(keep))
	for _, k := range keep {
		m[k] = true
	}
	_, err := s.Vault.SweepTaskProviders(m)
	return err
}

// SweepTaskProviders implements Store.
func (s *SpoolStore) SweepTaskProviders(ctx context.Context, keep []string) error {
	raw, err := json.Marshal(map[string]any{"keep": keep})
	if err != nil {
		return err
	}
	return s.do(ctx, spool.Job{Op: spool.OpSweepTaskProviders, Args: raw})
}
