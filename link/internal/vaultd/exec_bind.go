package vaultd

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ExecPATH is the only PATH used to resolve a bare command name, both when an approval is issued and when the
// approved command runs. The agent's own PATH is never consulted.
const ExecPATH = "/usr/local/bin:/usr/bin:/bin"

const (
	maxBindFileBytes = 8 << 20 // a file argument larger than this is "opaque" (not hashed)
	maxBindFiles     = 64
	// OpaqueSHA stands for a file argument that could not be hashed (unreadable or too large).
	OpaqueSHA = "opaque"
)

// ScriptBind is one regular-file argument and the hash of its content.
type ScriptBind struct {
	Path string `json:"path"`
	SHA  string `json:"sha256"`
}

// ExecBind is what an exec approval is bound to (PVAULT-NODE 3.3): the resolved absolute executable, the hash of
// the executable's content, the working directory, and the hash of every regular-file argument (the script an
// interpreter runs). The sha256 of argv is bound separately. Digest covers all of the above.
type ExecBind struct {
	ExePath string       `json:"exe_path"`
	ExeSHA  string       `json:"exe_sha256"`
	Cwd     string       `json:"cwd"`
	Scripts []ScriptBind `json:"scripts,omitempty"`
	Digest  string       `json:"digest"`

	// ExeAgentWritable: the executable, or a directory it sits in, can be replaced by the agent uid. Such an
	// approval is only ever "once".
	ExeAgentWritable bool `json:"exe_agent_writable"`
	// ScriptsOpaque: some file argument could not be hashed, so a later change to it would go unnoticed.
	// Such an approval is only ever "once".
	ScriptsOpaque bool `json:"scripts_opaque"`
}

// Remembrable reports whether a session/always approval is safe for this command.
func (b *ExecBind) Remembrable() bool { return b != nil && !b.ExeAgentWritable && !b.ScriptsOpaque }

// InspectExec resolves argv[0], hashes the executable and the file arguments, and returns the binding. cwd must
// be an absolute directory. agentUID decides ExeAgentWritable (0 = unknown, treated as writable).
func InspectExec(argv []string, cwd string, agentUID int) (*ExecBind, error) {
	if len(argv) == 0 || argv[0] == "" {
		return nil, errf("bad_request", "a command is required")
	}
	if !filepath.IsAbs(cwd) {
		return nil, errf("bad_request", "cwd must be an absolute path")
	}
	cwd = filepath.Clean(cwd)
	if fi, err := os.Stat(cwd); err != nil || !fi.IsDir() {
		return nil, errf("bad_request", "cwd is not a directory vaultd can see")
	}
	exe, err := resolveExe(argv[0], cwd)
	if err != nil {
		return nil, err
	}
	sum, err := hashFile(exe, -1)
	if err != nil {
		return nil, errf("bad_request", "cannot read the executable to bind the approval")
	}
	b := &ExecBind{ExePath: exe, ExeSHA: sum, Cwd: cwd}
	b.ExeAgentWritable = agentWritable(exe, agentUID)
	for _, a := range argv[1:] {
		if len(b.Scripts) >= maxBindFiles {
			b.ScriptsOpaque = true
			break
		}
		if a == "" || strings.HasPrefix(a, "-") || strings.ContainsRune(a, 0) {
			continue
		}
		p := a
		if !filepath.IsAbs(p) {
			p = filepath.Join(cwd, p)
		}
		fi, err := os.Stat(p)
		if err != nil {
			if errors.Is(err, os.ErrPermission) {
				b.Scripts = append(b.Scripts, ScriptBind{Path: filepath.Clean(p), SHA: OpaqueSHA})
				b.ScriptsOpaque = true
			}
			continue // not a file argument
		}
		if !fi.Mode().IsRegular() {
			continue
		}
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		h := OpaqueSHA
		if fi.Size() <= maxBindFileBytes {
			if s, err := hashFile(p, maxBindFileBytes); err == nil {
				h = s
			}
		}
		if h == OpaqueSHA {
			b.ScriptsOpaque = true
		}
		b.Scripts = append(b.Scripts, ScriptBind{Path: p, SHA: h})
	}
	d := sha256.New()
	put := func(s string) { d.Write([]byte(s)); d.Write([]byte{0}) }
	put("synus-exec-bind-v1")
	put(b.ExePath)
	put(b.ExeSHA)
	put(b.Cwd)
	for _, s := range b.Scripts {
		put(s.Path)
		put(s.SHA)
	}
	b.Digest = hex.EncodeToString(d.Sum(nil))
	return b, nil
}

func resolveExe(name, cwd string) (string, error) {
	var p string
	if strings.ContainsRune(name, filepath.Separator) || strings.ContainsRune(name, '/') {
		p = name
		if !filepath.IsAbs(p) {
			p = filepath.Join(cwd, p)
		}
	} else {
		for _, dir := range strings.Split(ExecPATH, ":") {
			c := filepath.Join(dir, name)
			if fi, err := os.Stat(c); err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0 {
				p = c
				break
			}
		}
		if p == "" {
			return "", errf("bad_request", "command not found in the fixed PATH %s", ExecPATH)
		}
	}
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", errf("bad_request", "command not found")
	}
	fi, err := os.Stat(r)
	if err != nil || !fi.Mode().IsRegular() {
		return "", errf("bad_request", "command is not a regular file")
	}
	return r, nil
}

// hashFile returns the hex sha256 of a file; limit < 0 means no cap, otherwise a longer file is an error.
func hashFile(path string, limit int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	var r io.Reader = f
	if limit >= 0 {
		r = io.LimitReader(f, limit+1)
	}
	n, err := io.Copy(h, r)
	if err != nil {
		return "", err
	}
	if limit >= 0 && n > limit {
		return "", errors.New("file is too large")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Matches checks b against what the user was shown (want, computed by another process with its own view of the
// filesystem). The executable path and hash must be equal; a file argument must be equal unless either side
// could not hash it. nil want means nothing was shown: refused.
func (b *ExecBind) Matches(want *ExecBind) error {
	if want == nil {
		return errf("bad_request", "the approval does not say what the user was shown")
	}
	if b.ExePath != want.ExePath || b.ExeSHA != want.ExeSHA || b.Cwd != want.Cwd {
		return errf("approval_invalid", "the executable or the working directory changed after the user approved")
	}
	have := map[string]string{}
	for _, s := range b.Scripts {
		have[s.Path] = s.SHA
	}
	for _, s := range want.Scripts {
		if h, ok := have[s.Path]; ok && h != OpaqueSHA && s.SHA != OpaqueSHA && h != s.SHA {
			return errf("approval_invalid", "a script changed after the user approved")
		}
	}
	return nil
}
