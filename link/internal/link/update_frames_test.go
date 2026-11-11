package link

import (
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synus/link/internal/update"
)

func TestHelloCarriesVersionsAndArch(t *testing.T) {
	e := newEnv(t)
	e.h.LinkVersion = "2.0.0+abc"
	e.h.AgentVersion = func() string { return "3.1.0+def" }
	e.h.FailedVersion = func(c string) string {
		if c == "link" {
			return "2.0.1+bad"
		}
		return ""
	}
	e.start(t)
	seen := e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	var d struct {
		NodeID       string            `json:"node_id"`
		AgentVersion string            `json:"agent_version"`
		LinkVersion  string            `json:"link_version"`
		Arch         string            `json:"arch"`
		UpdateFailed map[string]string `json:"update_failed"`
		RawResources json.RawMessage   `json:"resources"`
	}
	_ = json.Unmarshal(seen[len(seen)-1].Data, &d)
	if d.AgentVersion != "3.1.0+def" || d.LinkVersion != "2.0.0+abc" || d.Arch != runtime.GOARCH ||
		d.UpdateFailed["link"] != "2.0.1+bad" || len(d.UpdateFailed) != 1 || len(d.RawResources) == 0 {
		t.Fatalf("%+v", d)
	}
}

func TestLinkUpdateFrameAcksBeforeFinishAndPicksPlatformSHA(t *testing.T) {
	e := newEnv(t)
	var finished atomic.Int32
	order := make(chan string, 4)
	fu := &fakeUpdater{res: update.Result{Component: "link", Version: "1.0.0", Previous: "1.0.0",
		Finish: func() error { finished.Add(1); order <- "finish"; return nil }}}
	e.h.Updater = fu
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	want := strings.Repeat("b", 64)
	f := e.hub.send(t, c, TypeUpdate, UpdateData{Component: "link", Version: "2.0.0+abc",
		SHA256ByPlatform: map[string]string{platformKey: want, "linux-other": strings.Repeat("c", 64)}})
	seen := e.hub.waitFor(t, "link update ack", ackFor(f.ID))
	var d struct {
		OK         bool   `json:"ok"`
		Component  string `json:"component"`
		Restarting bool   `json:"restarting"`
		Target     string `json:"target_version"`
	}
	_ = json.Unmarshal(seen[len(seen)-1].Data, &d)
	if !d.OK || d.Component != "link" || !d.Restarting || d.Target != "2.0.0+abc" {
		t.Fatalf("%+v", d)
	}
	select {
	case <-order:
	case <-time.After(5 * time.Second):
		t.Fatal("Finish (the swap trigger) was not called after the ack")
	}
	fu.mu.Lock()
	defer fu.mu.Unlock()
	if fu.comp != "link" || fu.version != "2.0.0+abc" || fu.sh != want {
		t.Fatalf("updater got %q %q %q", fu.comp, fu.version, fu.sh)
	}
}

func TestUpdateFrameDefaultsToAgentAndReportsCode(t *testing.T) {
	e := newEnv(t)
	fu := &fakeUpdater{err: &update.Error{Code: update.CodePreviouslyFailed, Err: errors.New("x")}}
	e.h.Updater = fu
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	f := e.hub.send(t, c, TypeUpdate, UpdateData{Version: "1.0.1", SHA256: strings.Repeat("a", 64)})
	seen := e.hub.waitFor(t, "ack", ackFor(f.ID))
	var d struct {
		OK        bool   `json:"ok"`
		Code      string `json:"code"`
		Component string `json:"component"`
	}
	_ = json.Unmarshal(seen[len(seen)-1].Data, &d)
	fu.mu.Lock()
	defer fu.mu.Unlock()
	if d.OK || d.Code != "version_failed_before" || d.Component != "agent" || fu.comp != "agent" {
		t.Fatalf("%+v comp=%q", d, fu.comp)
	}
}
