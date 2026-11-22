package link

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStepTitleFromArgs(t *testing.T) {
	cases := []struct {
		tool    string
		args    map[string]any
		preview string
		want    string
	}{
		{"write_file", map[string]any{"path": "/home/a/synus/projects/x/report.md", "content": "..."}, "raw", "Write report.md"},
		{"patch", map[string]any{"mode": "patch", "patch": "*** Begin Patch\n*** Update File: src/app.go\n@@\n"}, "", "Edit app.go"},
		{"terminal", map[string]any{"command": "npm test\nnpm run lint"}, "", "Run npm test …"},
		{"web_search", map[string]any{"query": "best seo tools"}, "", "Search: best seo tools"},
		{"web_extract", map[string]any{"urls": []any{"https://www.example.com/a/"}}, "", "Open example.com/a"},
		{"todo", map[string]any{"todos": []any{}}, "", "Todo"},
		{"browser_click", nil, "button #buy", "Browser click: button #buy"},
		{"", nil, "", "Working"},
	}
	for _, c := range cases {
		if got := stepTitle(c.tool, c.args, c.preview); got != c.want {
			t.Errorf("%s: got %q want %q", c.tool, got, c.want)
		}
	}
	if got := stepTitle("terminal", map[string]any{"command": strings.Repeat("x", 500)}, ""); len([]rune(got)) > 90 {
		t.Errorf("long title %d runes", len([]rune(got)))
	}
}

func TestWrittenPaths(t *testing.T) {
	if p := writtenPaths("read_file", map[string]any{"path": "a"}, ""); p != nil {
		t.Fatalf("read counted as written: %v", p)
	}
	if p := writtenPaths("patch", map[string]any{"patch": "*** Add File: a.txt\n*** Update File: b/c.txt\n"}, ""); strings.Join(p, ",") != "a.txt,b/c.txt" {
		t.Fatalf("patch paths %v", p)
	}
	if p := writtenPaths("write_file", nil, "notes/plan.md"); strings.Join(p, ",") != "notes/plan.md" {
		t.Fatalf("preview path %v", p)
	}
	if p := writtenPaths("write_file", nil, "line one\nline two"); p != nil {
		t.Fatalf("multi-line preview taken as a path: %v", p)
	}
}

func TestMergeFilesKeepsIDsAndLiveWrites(t *testing.T) {
	have := []agentFile{{Path: "a.md", Action: "written", FileID: "f1"}, {Path: "live.txt", Action: "written"}}
	got := mergeFiles(have, []agentFile{{Path: "r.md", Action: "read"}, {Path: "a.md", Action: "written"}})
	b, _ := json.Marshal(got)
	if string(b) != `[{"path":"r.md","action":"read"},{"path":"a.md","action":"written","file_id":"f1"},{"path":"live.txt","action":"written"}]` {
		t.Fatalf("merged %s", b)
	}
}

func TestAgentStepDetailIsArgsAndResultIsPreview(t *testing.T) {
	h, cs, ts, _ := newAgentsHandler(t)
	h.mapEvent(ts, sev(1, "subagent.start", "subagent_id", "sa1", "goal", "G"))
	h.mapEvent(ts, sev(2, "subagent.tool", "subagent_id", "sa1", "tool_name", "web_search", "preview", "seo tools",
		"args", map[string]any{"query": "seo tools"}, "tool_call_id", "c1", "state", "started"))
	h.mapEvent(ts, sev(3, "subagent.tool", "subagent_id", "sa1", "tool_name", "web_search", "tool_call_id", "c1",
		"state", "completed", "preview", strings.Repeat("r", 5000)))
	steps := agentEvents(cs, KindAgentStep)
	if len(steps) != 2 {
		t.Fatalf("steps %v", steps)
	}
	s0 := payload(steps[0])["step"].(map[string]any)
	s1 := payload(steps[1])["step"].(map[string]any)
	if s0["title"] != "Search: seo tools" || s0["detail"] != `{"query":"seo tools"}` || s0["result"] != nil {
		t.Fatalf("start %v", s0)
	}
	if s1["detail"] != `{"query":"seo tools"}` || len(s1["result"].(string)) != maxAgentStepBytes || s1["state"] != "done" {
		t.Fatalf("end %v", s1)
	}
	// Arguments sent as a JSON string work too.
	h.mapEvent(ts, sev(4, "subagent.tool", "subagent_id", "sa1", "tool_name", "read_file", "args", `{"path":"docs/a.md"}`, "tool_call_id", "c2"))
	steps = agentEvents(cs, KindAgentStep)
	if s := payload(steps[len(steps)-1])["step"].(map[string]any); s["title"] != "Read a.md" {
		t.Fatalf("string args %v", s)
	}
}

func TestAgentLiveWrittenFiles(t *testing.T) {
	h, cs, ts, _ := newAgentsHandler(t)
	h.mapEvent(ts, sev(1, "subagent.start", "subagent_id", "sa1", "goal", "G"))
	for i := 0; i < 50; i++ {
		p := "out/f" + string(rune('A'+i%26)) + string(rune('a'+i/26)) + ".txt"
		h.mapEvent(ts, sev(2+i, "subagent.tool", "subagent_id", "sa1", "tool_name", "write_file", "args", map[string]any{"path": p}, "tool_call_id", "w"+p))
	}
	// The same file again is not listed twice.
	h.mapEvent(ts, sev(60, "subagent.tool", "subagent_id", "sa1", "tool_name", "write_file", "args", map[string]any{"path": "out/fAa.txt"}, "tool_call_id", "again"))
	time.Sleep(650 * time.Millisecond)
	files, _ := fold(cs)["sa1"]["files"].([]any)
	if len(files) != maxAgentLiveFiles {
		t.Fatalf("want %d live files, got %d", maxAgentLiveFiles, len(files))
	}
	f0 := files[0].(map[string]any)
	if f0["path"] != "out/fAa.txt" || f0["action"] != "written" {
		t.Fatalf("first file %v", f0)
	}
	sawUpdate := false
	for _, f := range agentEvents(cs, KindAgentUpdated) {
		_, sawUpdate = payload(f)["patch"].(map[string]any)["files"]
		if sawUpdate {
			break
		}
	}
	if !sawUpdate {
		t.Fatal("no agent_updated with files")
	}
}

func TestFinishedHelperFilesUploaded(t *testing.T) {
	hub := newFakeFileHub(t)
	h, cs, ts, _ := newAgentsHandler(t)
	home := t.TempDir()
	h.Home = filepath.Join(home, ".hermes")
	t.Setenv(ProjectsDirEnv, "")
	h.SetFiles(FileConfig{HubURL: hub.srv.URL, NodeToken: "tok", OutboxRoot: t.TempDir(), MaxUpload: 1024})
	proj := filepath.Join(home, "synus", "projects", "seo")
	_ = os.MkdirAll(proj, 0o755)
	_ = os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
	write := func(p, s string) { _ = os.WriteFile(p, []byte(s), 0o644) }
	ts.workDir = proj // the run's project: uploads stay inside it
	write(filepath.Join(proj, "keywords.csv"), "kw,vol\n")
	write(filepath.Join(proj, "notes.md"), "hi")
	write(filepath.Join(proj, "draft.md"), "a write the agent never confirmed")
	write(filepath.Join(home, "home.md"), "outside the project")
	write(filepath.Join(home, ".ssh", "id_rsa"), "secret")
	write(filepath.Join(proj, "big.bin"), strings.Repeat("x", 2048))
	outside := filepath.Join(t.TempDir(), "elsewhere.txt")
	write(outside, "no")

	h.mapEvent(ts, sev(1, "subagent.start", "subagent_id", "sa1", "goal", "G"))
	h.mapEvent(ts, sev(2, "subagent.tool", "subagent_id", "sa1", "tool_name", "write_file",
		"args", map[string]any{"path": filepath.Join(proj, "keywords.csv")}, "tool_call_id", "c1"))
	h.mapEvent(ts, sev(3, "subagent.tool", "subagent_id", "sa1", "tool_name", "write_file",
		"args", map[string]any{"path": filepath.Join(proj, "draft.md")}, "tool_call_id", "c2"))
	h.mapEvent(ts, sev(4, "subagent.complete", "subagent_id", "sa1", "status", "completed", "summary", "ok",
		"files_written", []any{filepath.Join(proj, "keywords.csv"), "notes.md", "~/.ssh/id_rsa", "~/home.md",
			filepath.Join(proj, "big.bin"), outside, filepath.Join(proj, "missing.txt")}))

	deadline := time.Now().Add(5 * time.Second)
	var fileEvents []map[string]any
	for time.Now().Before(deadline) {
		fileEvents = agentEvents(cs, KindFile)
		if len(fileEvents) >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	fileEvents = agentEvents(cs, KindFile)
	if len(fileEvents) != 2 {
		t.Fatalf("want 2 uploads (keywords.csv, notes.md), got %d: %v (names %v)", len(fileEvents), fileEvents, hub.names)
	}
	for _, f := range fileEvents {
		if payload(f)["agent_id"] != "sa1" || payload(f)["file_id"] == "" {
			t.Fatalf("file event %v", f)
		}
	}
	hub.mu.Lock()
	names := strings.Join(hub.names, ",")
	hub.mu.Unlock()
	if names != "notes.md,keywords.csv" && names != "keywords.csv,notes.md" {
		t.Fatalf("uploaded %s", names)
	}
	// The agent's files now carry the file ids.
	var last map[string]any
	for _, f := range agentEvents(cs, KindAgentUpdated) {
		if _, ok := payload(f)["patch"].(map[string]any)["files"]; ok {
			last = payload(f)
		}
	}
	if last == nil {
		t.Fatal("no files update after upload")
	}
	withID := map[string]bool{}
	for _, x := range last["patch"].(map[string]any)["files"].([]any) {
		m := x.(map[string]any)
		if id, _ := m["file_id"].(string); id != "" {
			withID[baseName(m["path"].(string))] = true
		}
	}
	if !withID["keywords.csv"] || !withID["notes.md"] || len(withID) != 2 {
		t.Fatalf("file ids %v", withID)
	}
}

func TestResolveAgentFileRelativeToProject(t *testing.T) {
	home := t.TempDir()
	t.Setenv(ProjectsDirEnv, "")
	t.Setenv(InboxEnv, "")
	h := &Handler{Home: filepath.Join(home, ".hermes")}
	proj := filepath.Join(home, "synus", "projects", "site")
	other := filepath.Join(home, "synus", "projects", "other")
	inbox := filepath.Join(home, "synus", "inbox", "task-x")
	for _, p := range []string{filepath.Join(proj, "out.md"), filepath.Join(home, "out.md"), filepath.Join(proj, ".env"),
		filepath.Join(other, "secret.md"), filepath.Join(inbox, "upload.pdf")} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	open := func(p, workDir string) (string, error) {
		real, f, err := h.resolveAgentFile(p, workDir, h.uploadScopeFor(&taskState{workDir: workDir}), 1<<20)
		if f != nil {
			f.Close()
		}
		return real, err
	}
	got, err := open("out.md", proj)
	want, _ := filepath.EvalSymlinks(filepath.Join(proj, "out.md"))
	if err != nil || got != want {
		t.Fatalf("project-relative: %q %v (want %q)", got, err, want)
	}
	got, err = open("out.md", "")
	want, _ = filepath.EvalSymlinks(filepath.Join(home, "out.md"))
	if err != nil || got != want {
		t.Fatalf("home-relative: %q %v (want %q)", got, err, want)
	}
	if _, err := open(".env", proj); err == nil {
		t.Fatal("a hidden project file must not be uploaded")
	}
	// A run is limited to its own folders: not the home or another project with a project set,
	// and never another project or another task's inbox without one.
	for _, c := range [][2]string{{filepath.Join(home, "out.md"), proj}, {filepath.Join(other, "secret.md"), proj},
		{filepath.Join(other, "secret.md"), ""}, {filepath.Join(inbox, "upload.pdf"), ""}} {
		if _, err := open(c[0], c[1]); err == nil {
			t.Fatalf("%s uploaded for workdir %q", c[0], c[1])
		}
	}
	if d := projectWorkDir(RunData{Context: &RunContext{Project: &ProjectRef{Slug: "site"}}}, h.Home); d != proj {
		t.Fatalf("workdir %q", d)
	}
	if d := projectWorkDir(RunData{Context: &RunContext{Project: &ProjectRef{Slug: "../x"}}}, h.Home); d != "" {
		t.Fatalf("invalid slug workdir %q", d)
	}
}

func TestResolveAgentFileRefusesSymlinkOut(t *testing.T) {
	home := t.TempDir()
	h := &Handler{Home: filepath.Join(home, ".hermes")}
	proj := filepath.Join(home, "proj")
	_ = os.MkdirAll(proj, 0o755)
	secret := filepath.Join(t.TempDir(), "key")
	_ = os.WriteFile(secret, []byte("secret"), 0o600)
	if err := os.Symlink(secret, filepath.Join(proj, "link.txt")); err != nil {
		t.Skip("symlinks not available:", err)
	}
	sc := h.uploadScopeFor(&taskState{workDir: proj})
	if _, f, err := h.resolveAgentFile("link.txt", proj, sc, 1<<20); err == nil {
		f.Close()
		t.Fatal("a symlink out of the project was opened")
	}
}

func TestTaskUploadBudget(t *testing.T) {
	b := &agentBook{}
	if !b.takeUploadBudget(maxTaskUploadBytes - 10) {
		t.Fatal("first file refused")
	}
	if b.takeUploadBudget(11) {
		t.Fatal("over the byte budget")
	}
	b.giveUploadBudget(maxTaskUploadBytes - 10)
	for i := 0; i < maxTaskUploadFiles; i++ {
		if !b.takeUploadBudget(1) {
			t.Fatalf("file %d refused", i)
		}
	}
	if b.takeUploadBudget(1) {
		t.Fatal("over the file budget")
	}
}

// TestHelperFilesUploadedWithoutFilesWritten is the live bug: the agent's completion arrives with
// an empty files_written (its per-turn cleanup drops the helper's write log first), so the paths
// of the helper's write_file calls are uploaded, but only files it changed after it started.
func TestHelperFilesUploadedWithoutFilesWritten(t *testing.T) {
	hub := newFakeFileHub(t)
	h, cs, ts, _ := newAgentsHandler(t)
	home := t.TempDir()
	h.Home = filepath.Join(home, ".hermes")
	t.Setenv(ProjectsDirEnv, "")
	t.Setenv(InboxEnv, "")
	h.SetFiles(FileConfig{HubURL: hub.srv.URL, NodeToken: "tok", OutboxRoot: t.TempDir(), MaxUpload: 1024})
	chat := filepath.Join(home, "synus", "chats", ts.threadID)
	_ = os.MkdirAll(chat, 0o755)
	old := filepath.Join(chat, "old.md")
	_ = os.WriteFile(old, []byte("existing file a failed write named"), 0o644)
	past := time.Now().Add(-time.Hour)
	_ = os.Chtimes(old, past, past)

	h.mapEvent(ts, sev(1, "subagent.start", "subagent_id", "sa1", "goal", "G"))
	csv := filepath.Join(chat, "planets-1.csv")
	_ = os.WriteFile(csv, []byte("name,moons\n"), 0o644)
	h.mapEvent(ts, sev(2, "subagent.tool", "subagent_id", "sa1", "tool_name", "write_file",
		"args", map[string]any{"path": csv}, "tool_call_id", "c1"))
	h.mapEvent(ts, sev(3, "subagent.tool", "subagent_id", "sa1", "tool_name", "write_file",
		"args", map[string]any{"path": old}, "tool_call_id", "c2"))
	h.mapEvent(ts, sev(4, "subagent.complete", "subagent_id", "sa1", "status", "completed", "summary", "ok",
		"files_written", []any{}))

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(agentEvents(cs, KindFile)) < 1 {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	if n := len(agentEvents(cs, KindFile)); n != 1 {
		t.Fatalf("want 1 upload (planets-1.csv), got %d (names %v)", n, hub.names)
	}
	hub.mu.Lock()
	names := strings.Join(hub.names, ",")
	hub.mu.Unlock()
	if names != "planets-1.csv" {
		t.Fatalf("uploaded %s", names)
	}
}
