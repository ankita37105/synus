package vaultd

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/nacl/box"

	"github.com/synus/link/internal/fingerprint"
)

const (
	agentUID = 1000
	linkUID  = 1001
)

var (
	agentPeer = Peer{UID: agentUID, PID: 4242}
	linkPeer  = Peer{UID: linkUID, PID: 4343}
	rootPeer  = Peer{UID: 0, PID: 1}
)

// tenv is a daemon plus a fake "browser" that holds the user's signing and inbox keys.
type tenv struct {
	t        *testing.T
	d        *Daemon
	user     string
	signPub  ed25519.PublicKey
	signPriv ed25519.PrivateKey
	inboxPub [32]byte
	inboxSk  [32]byte
	rosterTS int64
	site     *fakeSite // the scripted vault browser behind d.BrowserDial (fillSetup)
}

func newEnv(t *testing.T) *tenv {
	t.Helper()
	pinMem = 8                   // fast argon2 in tests
	trustConfirmRequired = false // tests that exercise the confirm gate switch it on
	st, err := OpenStore(tempStoreDir(t))
	if err != nil {
		t.Fatal(err)
	}
	d := NewWithStore(Config{AgentUID: agentUID, LinkUID: linkUID, CDPPorts: []int{9222}}, st)
	d.CDPOwnerCheck = func(string, int) (string, error) { return "uid", nil } // tests have no /proc listener to inspect
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	ip, isk, _ := box.GenerateKey(rand.Reader)
	return &tenv{t: t, d: d, user: "u_test", signPub: pub, signPriv: priv, inboxPub: *ip, inboxSk: *isk}
}

func (e *tenv) call(p Peer, op string, args any) Response {
	e.t.Helper()
	raw, _ := json.Marshal(args)
	return e.d.Handle(context.Background(), p, Request{V: 1, ID: "t", Op: op, Args: raw})
}

func (e *tenv) must(p Peer, op string, args any) map[string]any {
	e.t.Helper()
	r := e.call(p, op, args)
	if !r.OK {
		e.t.Fatalf("%s failed: %+v", op, r.Error)
	}
	b, _ := json.Marshal(r.Result)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m
}

func (e *tenv) wantErr(p Peer, op string, args any, code string) {
	e.t.Helper()
	r := e.call(p, op, args)
	if r.OK || r.Error == nil || r.Error.Code != code {
		e.t.Fatalf("%s: want error %q, got ok=%v err=%+v", op, code, r.OK, r.Error)
	}
}

// canonRoster builds the canonical roster string for the given nodes.
func (e *tenv) canonRoster(ts int64, nodes []RosterNode) string {
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })
	ns := make([]any, len(nodes))
	for i, n := range nodes {
		ns[i] = map[string]any{"fp": n.FP, "id": n.ID, "pub_b64": n.PubB64}
	}
	doc := map[string]any{"inbox_pub": enc(e.inboxPub[:]), "nodes": ns, "ts": json.Number(strconv.FormatInt(ts, 10)),
		"user_id": e.user, "v": json.Number("1")}
	var buf bytes.Buffer
	if err := writeCanon(&buf, doc); err != nil {
		e.t.Fatal(err)
	}
	return buf.String()
}

func (e *tenv) selfNode(id string) RosterNode {
	pub := e.d.S.kp.Public[:]
	return RosterNode{ID: id, PubB64: enc(pub), FP: fingerprint.Of(pub)}
}

func (e *tenv) signRoster(canon string) map[string]any {
	sig := ed25519.Sign(e.signPriv, append([]byte(rosterPrefix), canon...))
	return map[string]any{"roster": canon, "sig": enc(sig), "sign_pub": enc(e.signPub)}
}

// grant sends a roster listing this node (and extra siblings) and requires it accepted.
func (e *tenv) grant(extra ...RosterNode) {
	e.t.Helper()
	e.rosterTS++
	nodes := append([]RosterNode{e.selfNode("n_1")}, extra...)
	e.must(linkPeer, "pv_roster", e.signRoster(e.canonRoster(e.rosterTS, nodes)))
}

// putArgs encrypts a payload the way the browser does and returns pv.put data.
func (e *tenv) putArgs(id, typ string, version int64, payload map[string]any) map[string]any {
	ik := randBytes(32)
	return e.putArgsIK(id, typ, version, payload, ik, true)
}

func (e *tenv) putArgsIK(id, typ string, version int64, payload map[string]any, ik []byte, withIK bool) map[string]any {
	if _, ok := payload["v"]; !ok {
		payload["v"] = 1
	}
	pt, _ := json.Marshal(payload)
	ct, err := sealBlob(ik, pad(pt, 256), aadItem(e.user, id, typ, version))
	if err != nil {
		e.t.Fatal(err)
	}
	m := map[string]any{"user_id": e.user, "item_id": id, "version": version, "type": typ, "ct": enc(ct)}
	if withIK {
		sealed, err := box.SealAnonymous(nil, ik, &e.d.S.kp.Public, rand.Reader)
		if err != nil {
			e.t.Fatal(err)
		}
		m["sealed_ik"] = enc(sealed)
	}
	return m
}

const (
	idLogin = "AAAAAAAAAAAAAAAAAAAAAA"
	idEnv   = "BBBBBBBBBBBBBBBBBBBBBB"
)

func loginPayload() map[string]any {
	return map[string]any{"label": "Shop", "url": "https://shop.example/login", "origins": []any{"https://shop.example"},
		"username": "bob", "password": "pw-SENTINEL-1234", "totp_secret": "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ",
		"allowed_hosts": []any{"api.shop.example", "*.cdn.shop.example"}, "notes": ""}
}

func envPayload() map[string]any {
	return map[string]any{"label": "Shop API", "name": "SHOP_API_KEY", "value": "sk-SENTINEL-ENVKEY-0123456789abcdef",
		"allowed_hosts": []any{"api.shop.example"}, "notes": ""}
}

// ---- fake CDP browser ----

type fakeCDP struct {
	t   *testing.T
	srv *httptest.Server

	mu          sync.Mutex
	origin      string
	originAfter int    // after this many origin reads, switch to originLater
	originLater string // (0 = never)
	reads       int
	selectors   map[string]int64
	cookies     []map[string]any
	localStore  string
	focused     int64
	typed       []typedText
	keys        []string
	setCookies  []map[string]any
	scripts     []string
	clicked     bool
}

type typedText struct {
	node int64
	text string
}

func newFakeCDP(t *testing.T, origin string) *fakeCDP {
	f := &fakeCDP{t: t, origin: origin, selectors: map[string]int64{"input[name=email]": 11, "#pw": 12, "#otp": 13, "button[type=submit]": 14},
		localStore: "[]"}
	mux := http.NewServeMux()
	mux.HandleFunc("/json/list", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{{"id": "T1", "type": "page"}})
	})
	mux.HandleFunc("/devtools/page/T1", f.serveWS)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeCDP) url() string { return f.srv.URL }

func (f *fakeCDP) port() int {
	u, _ := url.Parse(f.srv.URL)
	p, _ := strconv.Atoi(u.Port())
	return p
}

func (f *fakeCDP) serveWS(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	for {
		_, data, err := c.Read(r.Context())
		if err != nil {
			return
		}
		var req struct {
			ID     int64           `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(data, &req)
		res := f.handle(req.Method, req.Params)
		out, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
		if err := c.Write(r.Context(), websocket.MessageText, out); err != nil {
			return
		}
	}
}

func (f *fakeCDP) handle(method string, params json.RawMessage) any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var p map[string]any
	_ = json.Unmarshal(params, &p)
	switch method {
	case "Runtime.evaluate":
		expr, _ := p["expression"].(string)
		switch {
		case expr == "location.origin":
			f.reads++
			o := f.origin
			if f.originAfter > 0 && f.reads > f.originAfter {
				o = f.originLater
			}
			return map[string]any{"result": map[string]any{"type": "string", "value": o}}
		case len(expr) > 14 && expr[:14] == "JSON.stringify":
			return map[string]any{"result": map[string]any{"type": "string", "value": f.localStore}}
		}
		f.scripts = append(f.scripts, expr)
		return map[string]any{"result": map[string]any{"type": "undefined"}}
	case "DOM.getDocument":
		return map[string]any{"root": map[string]any{"nodeId": 1}}
	case "DOM.querySelector":
		sel, _ := p["selector"].(string)
		return map[string]any{"nodeId": f.selectors[sel]}
	case "DOM.focus":
		f.focused = int64(p["nodeId"].(float64))
		return map[string]any{}
	case "DOM.resolveNode":
		return map[string]any{"object": map[string]any{"objectId": "obj-" + strconv.Itoa(int(p["nodeId"].(float64)))}}
	case "Runtime.callFunctionOn":
		if fn, _ := p["functionDeclaration"].(string); fn == "function(){ this.click(); }" {
			f.clicked = true
		}
		return map[string]any{}
	case "Input.insertText":
		f.typed = append(f.typed, typedText{f.focused, p["text"].(string)})
		return map[string]any{}
	case "Input.dispatchKeyEvent":
		f.keys = append(f.keys, p["type"].(string)+":"+p["key"].(string))
		return map[string]any{}
	case "Network.getAllCookies":
		return map[string]any{"cookies": f.cookies}
	case "Network.setCookies":
		cs, _ := p["cookies"].([]any)
		for _, c := range cs {
			f.setCookies = append(f.setCookies, c.(map[string]any))
		}
		return map[string]any{}
	case "Page.addScriptToEvaluateOnNewDocument":
		f.scripts = append(f.scripts, p["source"].(string))
		return map[string]any{"identifier": "1"}
	}
	return map[string]any{}
}

func (f *fakeCDP) typedTexts() []typedText {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]typedText(nil), f.typed...)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	dl := time.Now().Add(3 * time.Second)
	for time.Now().Before(dl) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

// tempStoreDir is a fresh 0700 directory (t.TempDir is 0755 on Linux and the store refuses that).
func tempStoreDir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	if err := os.Chmod(d, 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}
