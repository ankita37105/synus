package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nexus/engine/internal/contracts"
)

// fakeStore embeds the Store interface (nil) and overrides only ResolveKey.
type fakeStore struct {
	contracts.Store
	key     contracts.APIKey
	err     error
	gotUser string
	gotProv string
}

func (f *fakeStore) ResolveKey(_ context.Context, userID, provider string) (contracts.APIKey, error) {
	f.gotUser, f.gotProv = userID, provider
	return f.key, f.err
}

// rewriteTransport redirects every outbound request to an httptest server,
// recording the original host so tests can assert routing.
type rewriteTransport struct {
	target   *url.URL
	mu       sync.Mutex
	origHost string
}

func (rt *rewriteTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	rt.mu.Lock()
	rt.origHost = r.URL.Host
	rt.mu.Unlock()
	r2 := r.Clone(r.Context())
	r2.URL.Scheme = rt.target.Scheme
	r2.URL.Host = rt.target.Host
	return http.DefaultTransport.RoundTrip(r2)
}

func newTestGateway(t *testing.T, st contracts.Store, h http.Handler) (*gateway, *rewriteTransport) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	rt := &rewriteTransport{target: u}
	g := New(st).(*gateway)
	g.httpc = &http.Client{Transport: rt}
	return g, rt
}

func sse(w http.ResponseWriter, chunks ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	fl, _ := w.(http.Flusher)
	for _, c := range chunks {
		io.WriteString(w, c)
		if fl != nil {
			fl.Flush()
		}
	}
}

func TestProviderForModel(t *testing.T) {
	tests := []struct{ model, want string }{
		{"claude-3-5-sonnet-20241022", providerAnthropic},
		{"Claude-Opus-4", providerAnthropic},
		{"gpt-4o", providerOpenAI},
		{"chatgpt-4o-latest", providerOpenAI},
		{"o1-mini", providerOpenAI},
		{"o3", providerOpenAI},
		{"o4-mini", providerOpenAI},
		{"text-embedding-3-small", providerOpenAI},
		{"meta-llama/llama-3.1-70b", providerOpenRouter},
		{"anthropic/claude-3-opus", providerOpenRouter},
		{"mistral-large", providerOpenAI},
		{"  gpt-4  ", providerOpenAI},
	}
	for _, tc := range tests {
		t.Run(tc.model, func(t *testing.T) {
			if got := providerForModel(tc.model); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}

func TestSecretFor(t *testing.T) {
	tests := []struct {
		name    string
		key     contracts.APIKey
		env     string
		want    string
		wantErr string
	}{
		{"byok ok", contracts.APIKey{Kind: "byok", EncSecret: []byte("  sk-user \n")}, "", "sk-user", ""},
		{"byok empty", contracts.APIKey{Kind: "byok", EncSecret: []byte("   ")}, "", "", "empty"},
		{"nexus ok", contracts.APIKey{Kind: "nexus"}, " wholesale ", "wholesale", ""},
		{"nexus unset", contracts.APIKey{Kind: "nexus"}, "", "", "not set"},
		{"unknown kind", contracts.APIKey{Kind: "weird"}, "", "", "unknown key kind"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(WholesaleKeyEnv, tc.env)
			got, err := secretFor(tc.key)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err=%v want contains %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got %q,%v want %q", got, err, tc.want)
			}
		})
	}
}

func TestNewID(t *testing.T) {
	a, b := newID(), newID()
	if a == b || !strings.HasPrefix(a, "usg_") || len(a) != 4+24 {
		t.Fatalf("bad ids %q %q", a, b)
	}
}

func TestPricing(t *testing.T) {
	tests := []struct {
		model string
		want  price
	}{
		{"gpt-4o-mini-2024", pricing["gpt-4o-mini"]},
		{"gpt-4o", pricing["gpt-4o"]},
		{"gpt-4", pricing["gpt-4"]},
		{"gpt-4-turbo-preview", pricing["gpt-4-turbo"]},
		{"gpt-4.1-mini", pricing["gpt-4.1-mini"]},
		{"o1-mini", pricing["o1-mini"]},
		{"o1-preview", pricing["o1"]},
		{"o1-pro", pricing["o1-pro"]},
		{"o1-pro-2025-03-19", pricing["o1-pro"]},
		{"o3-pro", pricing["o3-pro"]},
		{"openai/o3-pro", pricing["o3-pro"]},
		{"o3", pricing["o3"]},
		{"gpt-4.5-preview", pricing["gpt-4.5"]},
		{"gpt-4-32k-0613", pricing["gpt-4-32k"]},
		{"openai/gpt-4o", pricing["gpt-4o"]},
		{"claude-3-5-haiku-latest", pricing["claude-3-5-haiku"]},
		{"CLAUDE-OPUS-4", pricing["claude-opus"]},
		{"totally-unknown", fallbackPrice},
		{"vendor/unknown", fallbackPrice},
	}
	for _, tc := range tests {
		t.Run(tc.model, func(t *testing.T) {
			if got := priceFor(tc.model); got != tc.want {
				t.Fatalf("got %+v want %+v", got, tc.want)
			}
		})
	}
}

func TestCostMicroUSD(t *testing.T) {
	tests := []struct {
		model   string
		in, out int
		want    int64
	}{
		{"gpt-4o", 1_000_000, 0, 2_500_000},
		{"gpt-4o", 0, 1_000_000, 10_000_000},
		{"gpt-4o-mini", 1000, 1000, 750}, // 150+600
		{"gpt-4o", 0, 0, 0},
		{"unknown", 1, 1, int64(fallbackPrice.inPerM + fallbackPrice.outPerM + 0.5)},
		{"gpt-4o", -5, -5, 0},       // negative clamps to 0
		{"claude-3-haiku", 3, 0, 1}, // 0.75 rounds to 1
	}
	for _, tc := range tests {
		if got := costMicroUSD(tc.model, tc.in, tc.out); got != tc.want {
			t.Errorf("%s %d/%d: got %d want %d", tc.model, tc.in, tc.out, got, tc.want)
		}
	}
}

func TestEstimateTokens(t *testing.T) {
	tests := []struct {
		in   string
		want int
	}{
		{"", 0}, {"a", 1}, {"abcd", 1}, {"abcde", 2}, {"日本語日本語日本語日本語", 3}, // runes, not bytes
	}
	for _, tc := range tests {
		if got := estimateTokens(tc.in); got != tc.want {
			t.Errorf("%q: got %d want %d", tc.in, got, tc.want)
		}
	}
	msgs := []contracts.Message{{Content: "abcd"}, {Content: ""}}
	if got := estimateMessagesTokens(msgs); got != (1+4)+(0+4) {
		t.Errorf("messages: got %d", got)
	}
	if estimateMessagesTokens(nil) != 0 {
		t.Error("nil msgs")
	}
}

func TestNormalizeRoleAndSplitSystem(t *testing.T) {
	for in, want := range map[string]string{
		"user": "user", "assistant": "assistant", "system": "system",
		"subagent": "assistant", "tool": "user", "": "user",
	} {
		if got := normalizeRole(in); got != want {
			t.Errorf("normalizeRole(%q)=%q want %q", in, got, want)
		}
	}
	sys, conv := splitSystem([]contracts.Message{
		{Role: "system", Content: "A"},
		{Role: "user", Content: "hi"},
		{Role: "system", Content: "  "},
		{Role: "system", Content: "B"},
		{Role: "subagent", Content: "sub"},
	})
	if sys != "A\n\nB" {
		t.Errorf("system=%q", sys)
	}
	if len(conv) != 2 || conv[1].Role != "assistant" || conv[0].Content != "hi" {
		t.Errorf("conv=%+v", conv)
	}
}

func TestScanSSE(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []sseEvent
	}{
		{"basic", "data: a\n\ndata: b\n\n", []sseEvent{{"", "a"}, {"", "b"}}},
		{"crlf", "data: a\r\n\r\ndata: b\r\n\r\n", []sseEvent{{"", "a"}, {"", "b"}}},
		{"multiline data", "data: a\ndata: b\n\n", []sseEvent{{"", "a\nb"}}},
		{"named event", "event: ping\ndata: x\n\n", []sseEvent{{"ping", "x"}}},
		{"comment ignored", ": hb\ndata: x\n\n", []sseEvent{{"", "x"}}},
		{"no trailing blank", "data: x", []sseEvent{{"", "x"}}},
		{"no space after colon", "data:x\n\n", []sseEvent{{"", "x"}}},
		{"only one space stripped", "data:  x\n\n", []sseEvent{{"", " x"}}},
		{"empty", "", nil},
		{"blank lines only", "\n\n\n", nil},
		{"unknown field ignored", "id: 1\ndata: x\n\n", []sseEvent{{"", "x"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got []sseEvent
			err := scanSSE(strings.NewReader(tc.in), func(e sseEvent) error { got = append(got, e); return nil })
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got %+v want %+v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("ev %d: got %+v want %+v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestScanSSELargeLineAndAbort(t *testing.T) {
	big := strings.Repeat("x", 200*1024)
	var got string
	if err := scanSSE(strings.NewReader("data: "+big+"\n\n"), func(e sseEvent) error { got = e.Data; return nil }); err != nil {
		t.Fatal(err)
	}
	if got != big {
		t.Fatalf("large line truncated: %d", len(got))
	}
	sentinel := errors.New("stop")
	n := 0
	err := scanSSE(strings.NewReader("data: a\n\ndata: b\n\n"), func(sseEvent) error { n++; return sentinel })
	if !errors.Is(err, sentinel) || n != 1 {
		t.Fatalf("err=%v n=%d", err, n)
	}
}

type errReader struct {
	s    string
	done bool
}

func (e *errReader) Read(p []byte) (int, error) {
	if e.done {
		return 0, errors.New("boom")
	}
	e.done = true
	return copy(p, e.s), nil
}

func TestScanSSEReadError(t *testing.T) {
	err := scanSSE(&errReader{s: "data: a\n\n"}, func(sseEvent) error { return nil })
	if err == nil || err.Error() != "boom" {
		t.Fatalf("err=%v", err)
	}
}

func TestChatValidation(t *testing.T) {
	g := New(&fakeStore{}).(*gateway)
	if _, err := g.Chat(context.Background(), contracts.ChatRequest{Model: " ", Messages: []contracts.Message{{Content: "x"}}}, nil); err == nil {
		t.Error("expected empty model error")
	}
	if _, err := g.Chat(context.Background(), contracts.ChatRequest{Model: "gpt-4o"}, nil); err == nil {
		t.Error("expected no messages error")
	}
}

func TestChatResolveKeyErrors(t *testing.T) {
	sentinel := errors.New("no key")
	g := New(&fakeStore{err: sentinel})
	_, err := g.Chat(context.Background(), contracts.ChatRequest{Model: "gpt-4o", Messages: []contracts.Message{{Role: "user", Content: "x"}}}, nil)
	if !errors.Is(err, sentinel) {
		t.Fatalf("err=%v", err)
	}
	g = New(&fakeStore{key: contracts.APIKey{Kind: "byok"}})
	if _, err = g.Chat(context.Background(), contracts.ChatRequest{Model: "gpt-4o", Messages: []contracts.Message{{Content: "x"}}}, nil); err == nil {
		t.Fatal("expected empty secret error")
	}
}

func TestChatOpenAIStreaming(t *testing.T) {
	var gotBody openAIRequest
	var gotAuth, gotPath string
	st := &fakeStore{key: contracts.APIKey{Kind: "byok", EncSecret: []byte("sk-test")}}
	g, rt := newTestGateway(t, st, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		json.NewDecoder(r.Body).Decode(&gotBody)
		sse(w,
			`data: {"choices":[{"delta":{"content":"Hel"}}]}`+"\n\n",
			": keepalive\n\n",
			"data: not-json\n\n",
			`data: {"choices":[{"delta":{"content":"lo"}}]}`+"\n\n",
			`data: {"choices":[],"usage":{"prompt_tokens":1000000,"completion_tokens":1000000}}`+"\n\n",
			"data: [DONE]\n\n",
		)
	}))
	var deltas []string
	u, err := g.Chat(context.Background(), contracts.ChatRequest{
		Model: "gpt-4o", UserID: "u1",
		Messages: []contracts.Message{{Role: "user", Content: "hi"}, {Role: "subagent", Content: "s"}},
	}, func(s string) { deltas = append(deltas, s) })
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(deltas, "") != "Hello" || len(deltas) != 2 {
		t.Errorf("deltas=%v", deltas)
	}
	if gotAuth != "Bearer sk-test" || gotPath != "/v1/chat/completions" {
		t.Errorf("auth=%q path=%q", gotAuth, gotPath)
	}
	if !gotBody.Stream || gotBody.StreamOptions == nil || !gotBody.StreamOptions.IncludeUsage || gotBody.Messages[1].Role != "assistant" {
		t.Errorf("body=%+v", gotBody)
	}
	if rt.origHost != "api.openai.com" || st.gotProv != providerOpenAI || st.gotUser != "u1" {
		t.Errorf("host=%q prov=%q user=%q", rt.origHost, st.gotProv, st.gotUser)
	}
	if u.InTok != 1_000_000 || u.OutTok != 1_000_000 || u.CostMicroUSD != 0 || u.UserID != "u1" || u.Model != "gpt-4o" || u.ID == "" || u.At.IsZero() {
		t.Errorf("usage=%+v", u)
	}
}

func TestChatOpenAIFallbackEstimate(t *testing.T) {
	st := &fakeStore{key: contracts.APIKey{Kind: "byok", EncSecret: []byte("k")}}
	g, _ := newTestGateway(t, st, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w, `data: {"choices":[{"delta":{"content":"abcdefgh"}}]}`+"\n\n")
	}))
	u, err := g.Chat(context.Background(), contracts.ChatRequest{Model: "gpt-4o", Messages: []contracts.Message{{Role: "user", Content: "abcd"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if u.InTok != 5 || u.OutTok != 2 {
		t.Errorf("usage=%+v", u)
	}
}

func TestChatOpenRouterHeadersAndRouting(t *testing.T) {
	var ref, title string
	st := &fakeStore{key: contracts.APIKey{Kind: "byok", EncSecret: []byte("or")}}
	g, rt := newTestGateway(t, st, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ref, title = r.Header.Get("HTTP-Referer"), r.Header.Get("X-Title")
		sse(w, `data: {"choices":[{"delta":{"content":"x"}}],"usage":{"prompt_tokens":2,"completion_tokens":3}}`+"\n\n")
	}))
	u, err := g.Chat(context.Background(), contracts.ChatRequest{Model: "meta-llama/llama-3.1-70b", Messages: []contracts.Message{{Content: "q"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rt.origHost != "openrouter.ai" || st.gotProv != providerOpenRouter || ref == "" || title == "" {
		t.Errorf("host=%q prov=%q ref=%q title=%q", rt.origHost, st.gotProv, ref, title)
	}
	if u.InTok != 2 || u.OutTok != 3 {
		t.Errorf("usage=%+v", u)
	}
}

func TestChatUpstreamErrors(t *testing.T) {
	tests := []struct {
		name, model string
		status      int
		body        string
		wantSub     string
	}{
		{"openai 401", "gpt-4o", 401, `{"error":"bad key"}`, "401"},
		{"openai 500 empty body", "gpt-4o", 500, "", "500"},
		{"anthropic 429", "claude-3-haiku", 429, "slow down", "slow down"},
		{"openrouter 502", "a/b", 502, "gateway", "openrouter"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			st := &fakeStore{key: contracts.APIKey{Kind: "byok", EncSecret: []byte("k")}}
			g, _ := newTestGateway(t, st, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}))
			u, err := g.Chat(context.Background(), contracts.ChatRequest{Model: tc.model, Messages: []contracts.Message{{Content: "x"}}}, nil)
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("err=%v want contains %q", err, tc.wantSub)
			}
			if u != (contracts.Usage{}) {
				t.Errorf("usage should be zero on error: %+v", u)
			}
		})
	}
}

func TestUpstreamErrorBodyBounded(t *testing.T) {
	st := &fakeStore{key: contracts.APIKey{Kind: "byok", EncSecret: []byte("k")}}
	g, _ := newTestGateway(t, st, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		io.WriteString(w, strings.Repeat("z", 10000))
	}))
	_, err := g.Chat(context.Background(), contracts.ChatRequest{Model: "gpt-4o", Messages: []contracts.Message{{Content: "x"}}}, nil)
	if err == nil || len(err.Error()) > 2200 {
		t.Fatalf("error not bounded: %v", err)
	}
}

func TestChatAnthropicStreaming(t *testing.T) {
	var gotBody anthropicRequest
	var key, ver, path string
	st := &fakeStore{key: contracts.APIKey{Kind: "byok", EncSecret: []byte("ak")}}
	g, rt := newTestGateway(t, st, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key, ver, path = r.Header.Get("x-api-key"), r.Header.Get("anthropic-version"), r.URL.Path
		json.NewDecoder(r.Body).Decode(&gotBody)
		sse(w,
			"event: message_start\n"+`data: {"type":"message_start","message":{"usage":{"input_tokens":100,"output_tokens":1}}}`+"\n\n",
			"event: content_block_delta\n"+`data: {"type":"content_block_delta","delta":{"text":"Hi "}}`+"\n\n",
			`data: {"type":"content_block_delta","delta":{"text":"there"}}`+"\n\n",
			`data: {"type":"ping"}`+"\n\n",
			`data: {"type":"message_delta","usage":{"output_tokens":42}}`+"\n\n",
			`data: {"type":"message_stop"}`+"\n\n",
		)
	}))
	var sb strings.Builder
	u, err := g.Chat(context.Background(), contracts.ChatRequest{
		Model: "claude-3-5-sonnet-latest",
		Messages: []contracts.Message{
			{Role: "system", Content: "be nice"}, {Role: "user", Content: "hello"},
		},
	}, func(s string) { sb.WriteString(s) })
	if err != nil {
		t.Fatal(err)
	}
	if sb.String() != "Hi there" {
		t.Errorf("text=%q", sb.String())
	}
	if key != "ak" || ver != anthropicAPIVersion || path != "/v1/messages" || rt.origHost != "api.anthropic.com" {
		t.Errorf("key=%q ver=%q path=%q host=%q", key, ver, path, rt.origHost)
	}
	if gotBody.System != "be nice" || len(gotBody.Messages) != 1 || gotBody.MaxTokens != DefaultMaxTokens || !gotBody.Stream {
		t.Errorf("body=%+v", gotBody)
	}
	if u.InTok != 100 || u.OutTok != 42 || u.CostMicroUSD != 0 {
		t.Errorf("usage=%+v", u)
	}
}

func TestChatAnthropicStreamErrorAndFallback(t *testing.T) {
	st := &fakeStore{key: contracts.APIKey{Kind: "byok", EncSecret: []byte("ak")}}
	g, _ := newTestGateway(t, st, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w,
			`data: {"type":"content_block_delta","delta":{"text":"part"}}`+"\n\n",
			`data: {"type":"error","error":{"type":"overloaded_error","message":"busy"}}`+"\n\n")
	}))
	_, err := g.Chat(context.Background(), contracts.ChatRequest{Model: "claude-3-haiku", Messages: []contracts.Message{{Content: "x"}}}, nil)
	if err == nil || !strings.Contains(err.Error(), "overloaded_error") {
		t.Fatalf("err=%v", err)
	}

	g2, _ := newTestGateway(t, st, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w, `data: {"type":"content_block_delta","delta":{"text":"abcdefgh"}}`+"\n\n")
	}))
	u, err := g2.Chat(context.Background(), contracts.ChatRequest{Model: "claude-3-haiku", Messages: []contracts.Message{{Content: "abcd"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if u.InTok != 5 || u.OutTok != 2 {
		t.Errorf("fallback usage=%+v", u)
	}
}

func TestChatContextCancelMidStream(t *testing.T) {
	st := &fakeStore{key: contracts.APIKey{Kind: "byok", EncSecret: []byte("k")}}
	release := make(chan struct{})
	g, _ := newTestGateway(t, st, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w, `data: {"choices":[{"delta":{"content":"a"}}]}`+"\n\n")
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer close(release)
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		_, err := g.Chat(ctx, contracts.ChatRequest{Model: "gpt-4o", Messages: []contracts.Message{{Content: "x"}}}, func(string) {
			select {
			case first <- struct{}{}:
			default:
			}
		})
		done <- err
	}()
	<-first
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected error after cancel")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Chat did not return after cancel")
	}
}

func TestChatNexusKeyUsesWholesaleEnv(t *testing.T) {
	t.Setenv(WholesaleKeyEnv, "whole")
	var auth string
	st := &fakeStore{key: contracts.APIKey{Kind: "nexus"}}
	g, _ := newTestGateway(t, st, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		sse(w, "data: [DONE]\n\n")
	}))
	if _, err := g.Chat(context.Background(), contracts.ChatRequest{Model: "gpt-4o", Messages: []contracts.Message{{Content: "x"}}}, nil); err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer whole" {
		t.Errorf("auth=%q", auth)
	}
}

func TestFallbackPriceIsConservative(t *testing.T) {
	for name, p := range pricing {
		if fallbackPrice.inPerM < p.inPerM || fallbackPrice.outPerM < p.outPerM {
			t.Errorf("fallback %+v cheaper than %s %+v", fallbackPrice, name, p)
		}
	}
	if priceFor("brand-new-model") != fallbackPrice {
		t.Error("unknown model must use fallback")
	}
}

func TestExportedHelpers(t *testing.T) {
	if ProviderForModel("claude-opus-4") != providerAnthropic || ProviderForModel("a/b") != providerOpenRouter || ProviderForModel("gpt-4o") != providerOpenAI {
		t.Error("ProviderForModel mismatch")
	}
	if EstimateMicroUSD("gpt-4o", 1_000_000, 1_000_000) != 12_500_000 {
		t.Error("EstimateMicroUSD mismatch")
	}
	if EstimateMicroUSD("unknown-x", 10, 10) != costMicroUSD("unknown-x", 10, 10) {
		t.Error("EstimateMicroUSD must share pricing table")
	}
}

func TestClampMaxTokens(t *testing.T) {
	for in, want := range map[int]int{0: DefaultMaxTokens, -3: DefaultMaxTokens, 1: 1, 500: 500, MaxMaxTokens: MaxMaxTokens, 1 << 20: MaxMaxTokens} {
		if got := clampMaxTokens(in); got != want {
			t.Errorf("clamp(%d)=%d want %d", in, got, want)
		}
	}
}

func TestChatSendsOutputCap(t *testing.T) {
	tests := []struct {
		name, model string
		reqMax      int
		wantMax     int
		wantCompl   int
	}{
		{"openai default", "gpt-4o", 0, DefaultMaxTokens, 0},
		{"openai explicit", "gpt-4o", 300, 300, 0},
		{"openai clamped", "gpt-4o", 1_000_000, MaxMaxTokens, 0},
		{"o-series uses max_completion_tokens", "o3-mini", 200, 0, 200},
		{"o-series default", "o1", 0, 0, DefaultMaxTokens},
		{"openrouter uses max_tokens", "openai/o3", 77, 77, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var raw map[string]any
			st := &fakeStore{key: contracts.APIKey{Kind: "byok", EncSecret: []byte("k")}}
			g, _ := newTestGateway(t, st, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				json.NewDecoder(r.Body).Decode(&raw)
				sse(w, "data: [DONE]\n\n")
			}))
			if _, err := g.Chat(context.Background(), contracts.ChatRequest{Model: tc.model, MaxTokens: tc.reqMax, Messages: []contracts.Message{{Content: "x"}}}, nil); err != nil {
				t.Fatal(err)
			}
			num := func(k string) int {
				v, ok := raw[k]
				if !ok {
					return 0
				}
				return int(v.(float64))
			}
			if num("max_tokens") != tc.wantMax || num("max_completion_tokens") != tc.wantCompl {
				t.Errorf("body=%v", raw)
			}
		})
	}

	// Anthropic: max_tokens always equals the clamped request value.
	for reqMax, want := range map[int]int{0: DefaultMaxTokens, 2048: 2048, 99999: MaxMaxTokens} {
		var body anthropicRequest
		st := &fakeStore{key: contracts.APIKey{Kind: "byok", EncSecret: []byte("k")}}
		g, _ := newTestGateway(t, st, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			json.NewDecoder(r.Body).Decode(&body)
			sse(w, `data: {"type":"message_stop"}`+"\n\n")
		}))
		if _, err := g.Chat(context.Background(), contracts.ChatRequest{Model: "claude-3-haiku", MaxTokens: reqMax, Messages: []contracts.Message{{Content: "x"}}}, nil); err != nil {
			t.Fatal(err)
		}
		if body.MaxTokens != want {
			t.Errorf("anthropic req=%d got max_tokens=%d want %d", reqMax, body.MaxTokens, want)
		}
	}
}

func TestChatCostByKeyKind(t *testing.T) {
	t.Setenv(WholesaleKeyEnv, "whole")
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w, `data: {"choices":[],"usage":{"prompt_tokens":1000000,"completion_tokens":1000000}}`+"\n\n")
	})
	for kind, want := range map[string]int64{"byok": 0, "nexus": 12_500_000} {
		st := &fakeStore{key: contracts.APIKey{Kind: kind, EncSecret: []byte("k")}}
		g, _ := newTestGateway(t, st, h)
		u, err := g.Chat(context.Background(), contracts.ChatRequest{Model: "gpt-4o", Messages: []contracts.Message{{Content: "x"}}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if u.CostMicroUSD != want || u.InTok != 1_000_000 || u.OutTok != 1_000_000 {
			t.Errorf("%s: usage=%+v want cost %d", kind, u, want)
		}
	}
}
