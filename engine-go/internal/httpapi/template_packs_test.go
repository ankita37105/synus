package httpapi

import (
	"strings"
	"testing"

	"github.com/synus/hub/internal/templates"
)

func TestPacksGalleryPreviewInstall(t *testing.T) {
	fr := &fakeRoutines{byBot: map[string][]templates.Routine{}}
	b := newTemplateHarness(t, fr)
	tok := b.register("alice-pack@example.com")

	g := b.must(200, b.call("GET", "/api/templates/packs", tok, nil), "gallery")
	packs := g["packs"].([]any)
	if len(packs) < 2 {
		t.Fatalf("packs: %d", len(packs))
	}

	pv := b.must(200, b.call("POST", "/api/templates/packs/preview", tok, map[string]any{"slug": "ops-bot"}), "preview")
	if pv["source"] != "gallery" || len(pv["bots"].([]any)) != 3 || pv["routines"].(float64) < 3 {
		t.Fatalf("preview %v", pv)
	}
	if fs := b.must(200, b.call("GET", "/api/bot-folders", tok, nil), "folders")["folders"].([]any); len(fs) != 0 {
		t.Fatalf("preview created folders: %v", fs)
	}
	if len(fr.created) != 0 {
		t.Fatal("preview created routines")
	}

	in := b.must(201, b.call("POST", "/api/templates/packs/install", tok, map[string]any{"slug": "ops-bot"}), "install")
	bots := in["bots"].([]any)
	if len(bots) != 3 || len(in["folders"].([]any)) != 1 {
		t.Fatalf("install %v", in)
	}
	first := bots[0].(map[string]any)
	if first["folder_id"] == "" || first["bot"].(map[string]any)["folder_id"] != first["folder_id"] {
		t.Fatalf("bot not in its folder: %v", first)
	}
	for _, x := range bots {
		for _, r := range x.(map[string]any)["routines"].([]any) {
			if r.(map[string]any)["enabled"] != false {
				t.Fatalf("routine enabled: %v", r)
			}
		}
	}
	if len(fr.created) < 3 {
		t.Fatalf("routines created: %v", fr.created)
	}
	if len(b.eventKinds("bot_update")) < 3 || len(b.eventKinds("bot_folder_update")) != 1 {
		t.Fatalf("events: bots %d folders %d", len(b.eventKinds("bot_update")), len(b.eventKinds("bot_folder_update")))
	}

	// Errors.
	b.wantErr(404, "not_found", b.call("POST", "/api/templates/packs/install", tok, map[string]any{"slug": "nope"}), "unknown pack")
	b.wantErr(400, "invalid_request", b.call("POST", "/api/templates/packs/install", tok, map[string]any{}), "neither")
	b.wantErr(400, "invalid_template", b.call("POST", "/api/templates/packs/preview", tok, map[string]any{"manifest": map[string]any{"format": "synus.pack/v1", "name": "x", "bots": []any{}}}), "no bots")
}

func TestPackInstallUploadAndExport(t *testing.T) {
	b := newTemplateHarness(t, &fakeRoutines{byBot: map[string][]templates.Routine{}})
	alice, bob := b.register("a-packup@example.com"), b.register("b-packup@example.com")
	f := b.must(201, b.call("POST", "/api/bot-folders", alice, map[string]any{"name": "Team"}), "folder")["folder"].(map[string]any)
	for _, n := range []string{"One", "Two"} {
		b.must(201, b.call("POST", "/api/bots", alice, map[string]any{"name": "Pack " + n, "instructions": "You are " + n + ".", "folder_id": f["id"]}), "bot")
	}
	ex := b.must(200, b.call("POST", "/api/bot-folders/"+f["id"].(string)+"/pack", alice, nil), "export")
	pack := ex["pack"].(map[string]any)
	if pack["format"] != "synus.pack/v1" || len(pack["bots"].([]any)) != 2 {
		t.Fatalf("export %v", pack)
	}
	// Another user installs the exported file.
	in := b.must(201, b.call("POST", "/api/templates/packs/install", bob, map[string]any{"manifest": pack}), "install export")
	if len(in["bots"].([]any)) != 2 {
		t.Fatalf("install %v", in)
	}
	b.wantErr(404, "not_found", b.call("POST", "/api/bot-folders/"+f["id"].(string)+"/pack", bob, nil), "foreign folder")

	// A secret refuses the export.
	b.must(201, b.call("POST", "/api/bots", alice, map[string]any{"name": "Leak", "instructions": "Token ghp_0123456789abcdefghijABCDEFGHIJ012345", "folder_id": f["id"]}), "leak bot")
	rec := b.call("POST", "/api/bot-folders/"+f["id"].(string)+"/pack", alice, nil)
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "secret_found") {
		t.Fatalf("secret export: %d %s", rec.Code, rec.Body.String())
	}
}
