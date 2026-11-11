package llm

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/http"
	"strings"
	"testing"

	"golang.org/x/image/bmp"
)

func testImg(w, h int, opaque bool) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			a := uint8(255)
			if !opaque && x < w/2 {
				a = 0
			}
			img.Set(x, y, color.NRGBA{uint8(x), uint8(y), 128, a})
		}
	}
	return img
}

func encodePNG(img image.Image) []byte {
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

func TestPrepareImageFormatsAndDownscale(t *testing.T) {
	var jb, gb, bb bytes.Buffer
	_ = jpeg.Encode(&jb, testImg(64, 48, true), nil)
	_ = gif.Encode(&gb, testImg(32, 32, true), nil)
	_ = bmp.Encode(&bb, testImg(20, 20, true))
	for name, data := range map[string][]byte{"png": encodePNG(testImg(30, 30, true)), "jpeg": jb.Bytes(), "gif": gb.Bytes(), "bmp": bb.Bytes()} {
		p, err := PrepareImage(data)
		if err != nil || p.Type != "image" || p.MIME != "image/jpeg" || len(p.Data) == 0 {
			t.Errorf("%s: %+v %v", name, p.MIME, err)
		}
	}
	// Transparent images stay PNG.
	p, err := PrepareImage(encodePNG(testImg(30, 30, false)))
	if err != nil || p.MIME != "image/png" {
		t.Fatalf("alpha: %q %v", p.MIME, err)
	}
	// Big images are scaled so the long side is 1568.
	p, err = PrepareImage(encodePNG(testImg(3136, 200, true)))
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(p.Data))
	if err != nil || cfg.Width != MaxImageSide || cfg.Height != 100 {
		t.Fatalf("scaled to %dx%d (%v)", cfg.Width, cfg.Height, err)
	}
	if _, err := PrepareImage([]byte("not an image")); err == nil {
		t.Fatal("garbage accepted")
	}
}

func TestPrepareImageRejectsBomb(t *testing.T) {
	// A valid PNG header declaring 10000x10000 (100 MP) with tiny content.
	var b bytes.Buffer
	_ = png.Encode(&b, image.NewGray(image.Rect(0, 0, 10, 10)))
	data := b.Bytes()
	// IHDR: width/height at bytes 16..24, CRC (over type+data) at 29..33.
	copy(data[16:20], []byte{0, 0, 0x27, 0x10})
	copy(data[20:24], []byte{0, 0, 0x27, 0x10})
	binary.BigEndian.PutUint32(data[29:33], crc32.ChecksumIEEE(data[12:29]))
	if _, err := PrepareImage(data); err != ErrImageTooLarge {
		t.Fatalf("want ErrImageTooLarge, got %v", err)
	}
}

func TestImageBudget(t *testing.T) {
	var b ImageBudget
	data := encodePNG(testImg(16, 16, true))
	for i := 0; i < MaxImages; i++ {
		if _, err := b.Add(data); err != nil {
			t.Fatalf("image %d: %v", i, err)
		}
	}
	if _, err := b.Add(data); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatalf("5th image: %v", err)
	}
}

var onePx = func() Part {
	p, err := PrepareImage(encodePNG(testImg(4, 4, true)))
	if err != nil {
		panic(err)
	}
	return p
}()

func imageReq() Request {
	return Request{Model: "m", Messages: []Message{
		{Role: "user", Content: "plain"},
		{Role: "user", Parts: []Part{TextPart("look"), onePx}},
	}}
}

func TestOpenAIChat_ImageParts(t *testing.T) {
	var body map[string]any
	c := newTestClient(t, StyleOpenAIChat, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body = readBody(t, r)
		sse(w, `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`+"\n\n", "data: [DONE]\n\n")
	}))
	if _, _, _, _, err := collect(c, imageReq()); err != nil {
		t.Fatal(err)
	}
	msgs := body["messages"].([]any)
	if msgs[0].(map[string]any)["content"] != "plain" {
		t.Fatalf("text-only changed: %v", msgs[0])
	}
	parts := msgs[1].(map[string]any)["content"].([]any)
	img := parts[1].(map[string]any)
	url := img["image_url"].(map[string]any)["url"].(string)
	if parts[0].(map[string]any)["text"] != "look" || img["type"] != "image_url" ||
		url != "data:"+onePx.MIME+";base64,"+base64.StdEncoding.EncodeToString(onePx.Data) {
		t.Fatalf("bad parts: %v", parts)
	}
}

func TestOpenAIResponses_ImageParts(t *testing.T) {
	var body map[string]any
	c := newTestClient(t, StyleOpenAIResponses, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body = readBody(t, r)
		sse(w, `data: {"type":"response.output_text.delta","delta":"ok"}`+"\n\n",
			`data: {"type":"response.completed","response":{}}`+"\n\n")
	}))
	if _, _, _, _, err := collect(c, imageReq()); err != nil {
		t.Fatal(err)
	}
	in := body["input"].([]any)
	if in[0].(map[string]any)["content"] != "plain" {
		t.Fatalf("text-only changed: %v", in[0])
	}
	parts := in[1].(map[string]any)["content"].([]any)
	txt, img := parts[0].(map[string]any), parts[1].(map[string]any)
	if txt["type"] != "input_text" || txt["text"] != "look" || img["type"] != "input_image" ||
		!strings.HasPrefix(img["image_url"].(string), "data:"+onePx.MIME+";base64,") {
		t.Fatalf("bad parts: %v", parts)
	}
}

func TestAnthropic_ImageParts(t *testing.T) {
	var body map[string]any
	c := newTestClient(t, StyleAnthropic, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body = readBody(t, r)
		sse(w, `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`+"\n\n",
			`data: {"type":"message_stop"}`+"\n\n")
	}))
	if _, _, _, _, err := collect(c, imageReq()); err != nil {
		t.Fatal(err)
	}
	// Consecutive user turns merge into one message: plain, look, image.
	blocks := body["messages"].([]any)[0].(map[string]any)["content"].([]any)
	if len(blocks) != 3 || blocks[0].(map[string]any)["text"] != "plain" || blocks[1].(map[string]any)["text"] != "look" {
		t.Fatalf("bad blocks: %v", blocks)
	}
	raw, _ := json.Marshal(blocks[2])
	want := `{"source":{"data":"` + base64.StdEncoding.EncodeToString(onePx.Data) + `","media_type":"` + onePx.MIME + `","type":"base64"},"type":"image"}`
	if string(raw) != want {
		t.Fatalf("image block %s\nwant %s", raw, want)
	}
}
