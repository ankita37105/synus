package cloudagent

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/synus/hub/internal/connectortools"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/files"
	"github.com/synus/hub/internal/llm"
)

func pngBytes(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 99, 255})
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

func (h *harness) putFile(name, mime string, data []byte) files.File {
	h.t.Helper()
	f, err := h.fs.Put(context.Background(), files.File{UserID: h.user, Name: name, Mime: mime}, data)
	if err != nil {
		h.t.Fatal(err)
	}
	return f
}

func imageParts(m llm.Message) (n int) {
	for _, p := range m.Parts {
		if p.Type == "image" {
			n++
		}
	}
	return
}

func lastUser(req llm.Request) llm.Message {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "user" {
			return req.Messages[i]
		}
	}
	return llm.Message{}
}

func answerFake(text string) *fakeLLM {
	return &fakeLLM{script: func(int, llm.Request, func(llm.Delta) error) (llm.Message, error) {
		return llm.Message{Role: "assistant", Content: text}, nil
	}}
}

func TestAttachedImageIsSentAsPart(t *testing.T) {
	h := newHarness(t, nil)
	f := h.putFile("cat.png", "image/png", pngBytes(1700, 60))
	txt := h.putFile("notes.txt", "text/plain", []byte("hello"))
	tk := h.task("what is this?\n[Attached file: cat.png (file_id: " + f.ID + ")]\n[Attached file: notes.txt (file_id: " + txt.ID + ")]")
	fake := answerFake("a gradient")
	if err := h.start(tk, fake); err != nil {
		t.Fatal(err)
	}
	h.waitStatus(tk.ID, contracts.TaskDone)
	m := lastUser(fake.requests()[0])
	if imageParts(m) != 1 || m.Parts[0].Type != "text" || !strings.Contains(m.Parts[0].Text, "what is this?") {
		t.Fatalf("parts %+v", m.Parts)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(m.Parts[1].Data))
	if err != nil || cfg.Width != llm.MaxImageSide {
		t.Fatalf("image not downscaled: %v %+v", err, cfg)
	}
}

func TestAttachedImageCapAndBadImage(t *testing.T) {
	h := newHarness(t, nil)
	var refs []string
	for i := 0; i < 6; i++ {
		f := h.putFile("a.png", "image/png", pngBytes(8, 8))
		refs = append(refs, "[Attached file: a.png (file_id: "+f.ID+")]")
	}
	bad := h.putFile("bad.jpg", "image/jpeg", []byte("nope"))
	refs = append(refs, "[Attached file: bad.jpg (file_id: "+bad.ID+")]")
	tk := h.task("look\n" + strings.Join(refs, "\n"))
	fake := answerFake("ok")
	_ = h.start(tk, fake)
	h.waitStatus(tk.ID, contracts.TaskDone)
	m := lastUser(fake.requests()[0])
	if imageParts(m) != llm.MaxImages {
		t.Fatalf("%d images, want %d", imageParts(m), llm.MaxImages)
	}
	var notes int
	for _, p := range m.Parts {
		if p.Type == "text" && strings.Contains(p.Text, "could not be shown") {
			notes++
		}
	}
	if notes != 3 { // 2 over the cap + the corrupt one
		t.Fatalf("notes = %d, parts %+v", notes, m.Parts)
	}
}

func TestReadFileOnImageAttachesToNextCall(t *testing.T) {
	for _, tool := range []string{"read_file", "view_image"} {
		t.Run(tool, func(t *testing.T) {
			h := newHarness(t, nil)
			f := h.putFile("chart.png", "image/png", pngBytes(50, 50))
			tk := h.task("describe my chart (id " + f.ID + ")")
			fake := &fakeLLM{script: func(n int, req llm.Request, _ func(llm.Delta) error) (llm.Message, error) {
				if n == 1 {
					return llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{call("c1", tool, `{"file_id":"`+f.ID+`"}`)}}, nil
				}
				return llm.Message{Role: "assistant", Content: "a chart"}, nil
			}}
			_ = h.start(tk, fake)
			h.waitStatus(tk.ID, contracts.TaskDone)
			reqs := fake.requests()
			if len(reqs) != 2 {
				t.Fatalf("%d requests", len(reqs))
			}
			msgs := reqs[1].Messages
			tr := msgs[len(msgs)-2]
			if tr.Role != "tool" || tr.Content != "image attached for you to view" {
				t.Fatalf("tool result %+v", tr)
			}
			if imageParts(msgs[len(msgs)-1]) != 1 || msgs[len(msgs)-1].Role != "user" {
				t.Fatalf("image not attached: %+v", msgs[len(msgs)-1])
			}
			hasSpec := false
			for _, s := range reqs[0].Tools {
				hasSpec = hasSpec || s.Name == "view_image"
			}
			if !hasSpec {
				t.Fatal("view_image not offered")
			}
		})
	}
}

func TestNonVisionModelFallback(t *testing.T) {
	h := newHarness(t, nil)
	f := h.putFile("cat.png", "image/png", pngBytes(10, 10))
	tk := h.task("what is this?\n[Attached file: cat.png (file_id: " + f.ID + ")]")
	fake := &fakeLLM{script: func(n int, req llm.Request, _ func(llm.Delta) error) (llm.Message, error) {
		if llm.HasImages(req.Messages) {
			return llm.Message{}, &llm.Error{Status: 400, Message: "openai: this model does not support image input"}
		}
		return llm.Message{Role: "assistant", Content: "I can only read the text."}, nil
	}}
	_ = h.start(tk, fake)
	h.waitStatus(tk.ID, contracts.TaskDone)
	reqs := fake.requests()
	if len(reqs) != 2 || llm.HasImages(reqs[1].Messages) {
		t.Fatalf("expected one retry without images, got %d requests", len(reqs))
	}
	if !strings.Contains(lastUser(reqs[1]).Content, "image omitted") {
		t.Fatalf("no omission note: %+v", lastUser(reqs[1]))
	}
	msgs, _ := h.st.ListMessages(context.Background(), h.user, tk.ThreadID)
	got := msgs[len(msgs)-1].Content
	if !strings.Contains(got, "can't see images") || !strings.Contains(got, "claude-opus-5-5") || !strings.Contains(got, "I can only read the text.") {
		t.Fatalf("answer %q", got)
	}
}

func TestNon400OrUnrelatedErrorsDoNotRetry(t *testing.T) {
	for _, e := range []error{&llm.Error{Status: 400, Message: "max_tokens too large"}, &llm.Error{Status: 500, Message: "image service down"}} {
		h := newHarness(t, nil)
		f := h.putFile("c.png", "image/png", pngBytes(10, 10))
		tk := h.task("x\n[Attached file: c.png (file_id: " + f.ID + ")]")
		fake := &fakeLLM{script: func(int, llm.Request, func(llm.Delta) error) (llm.Message, error) { return llm.Message{}, e }}
		_ = h.start(tk, fake)
		h.waitStatus(tk.ID, contracts.TaskFailed)
		if n := len(fake.requests()); n != 1 {
			t.Fatalf("%v: %d requests", e, n)
		}
	}
}

func TestReadOnlyToolsGetNoApprovalNote(t *testing.T) {
	h := newHarness(t, func(c *Config) {
		c.ConnectorTools = func(context.Context, string) ([]connectortools.Tool, error) {
			return []connectortools.Tool{{Name: "find_skills", Description: "skills", Params: json.RawMessage(`{"type":"object"}`)}}, nil
		}
	})
	tk := h.task("hi")
	fake := answerFake("ok")
	_ = h.start(tk, fake)
	h.waitStatus(tk.ID, contracts.TaskDone)
	if sys := fake.requests()[0].Messages[0].Content; strings.Contains(sys, "approval") {
		t.Fatalf("approval note added for read-only tools: %q", sys)
	}
}
