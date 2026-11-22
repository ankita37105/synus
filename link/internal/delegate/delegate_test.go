package delegate

import (
	"errors"
	"net"
	"strings"
	"testing"
)

func TestNormalize(t *testing.T) {
	cases := []struct {
		name string
		r    Request
		ok   bool
	}{
		{"delegate ok", Request{Op: OpDelegate, Goal: "build it"}, true},
		{"explicit node", Request{Op: OpDelegate, Goal: "g", Target: "node_1-a"}, true},
		{"empty goal", Request{Op: OpDelegate, Goal: "  "}, false},
		{"goal too long", Request{Op: OpDelegate, Goal: strings.Repeat("a", MaxGoalBytes+1)}, false},
		{"bad target", Request{Op: OpDelegate, Goal: "g", Target: "../x"}, false},
		{"tag target", Request{Op: OpDelegate, Goal: "g", Target: "tag:web"}, true},
		{"tag target dots", Request{Op: OpDelegate, Goal: "g", Target: "tag:gpu.a_1-x"}, true},
		{"empty tag", Request{Op: OpDelegate, Goal: "g", Target: "tag:"}, false},
		{"bad tag", Request{Op: OpDelegate, Goal: "g", Target: "tag:../x"}, false},
		{"tag leading dash", Request{Op: OpDelegate, Goal: "g", Target: "tag:-web"}, false},
		{"tag too long", Request{Op: OpDelegate, Goal: "g", Target: "tag:" + strings.Repeat("a", 33)}, false},
		{"bad slug", Request{Op: OpDelegate, Goal: "g", ProjectSlug: "A b"}, false},
		{"bad task", Request{Op: OpDelegate, Goal: "g", TaskID: "a b"}, false},
		{"wait ok", Request{Op: OpWait, ChildID: "c-1"}, true},
		{"wait bad id", Request{Op: OpWait, ChildID: ""}, false},
		{"unknown op", Request{Op: "rm"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := c.r
			if err := r.Normalize(); (err == nil) != c.ok {
				t.Fatalf("err=%v", err)
			}
			if c.ok && c.r.Op == OpDelegate && r.Target == "" {
				t.Error("target must default to auto")
			}
		})
	}
}

func TestNormalizeTagTargetIsLowercased(t *testing.T) {
	r := Request{Op: OpDelegate, Goal: "g", Target: " tag:Web "}
	if err := r.Normalize(); err != nil || r.Target != "tag:web" {
		t.Fatalf("target %q err %v", r.Target, err)
	}
}

type pipeConn struct{ net.Conn }

func TestAuthFor(t *testing.T) {
	peer := func(uid int, err error) func(net.Conn) (int, error) {
		return func(net.Conn) (int, error) { return uid, err }
	}
	allowed := map[int]bool{1000: true, 998: true}
	cases := []struct {
		name string
		uid  int
		err  error
		ok   bool
	}{
		{"agent", 1000, nil, true},
		{"link itself", 998, nil, true},
		{"other user", 1001, nil, false},
		{"root is not special", 0, nil, false},
		{"unknown platform (permission bits only)", -1, nil, true},
		{"credentials error denies", 0, errors.New("boom"), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := AuthFor(allowed, peer(c.uid, c.err))(pipeConn{})
			if (err == nil) != c.ok {
				t.Fatalf("err=%v", err)
			}
		})
	}
}
