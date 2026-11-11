# Synus hub load harness

Pure Go (module `synus-loadtest`, only dependency `nhooyr.io/websocket`). It builds `engine-go/cmd/synus-hub`
fresh (retrying while the tree is broken), starts it on loopback with a throw-away SQLite data dir and drives it.
It refuses any non-loopback `-url`.

```
cd tests/load
export PATH="/c/Program Files/Go/bin:$PATH"
go build -o synload.exe .
./synload.exe -users 40 -duration 30s -events 500 -tiers 50,200,500 -tier-steady 10s
```

Useful flags: `-skip-build -bin .bin/synus-hub-load.exe` (reuse the last binary; first CGO build takes up to 15 min,
incremental ones 2-3 min), `-pprof=false`, `-think 0` (closed loop), `-ws-compress=false`.

What it does: register N users, login burst, touch every vault (cold open), seed each user's sync log through a fake
node streaming `-events` deltas, open N `/api/sync` websockets (full replay, plus a 5-socket serial baseline), a mixed
REST/chat phase with all sockets open, then fake-node tiers (join token -> register -> `/api/node/link` hello/resources
heartbeats -> mass disconnect). Results go to `results/run-<time>/` (results.json, CPU/heap/mutex/block profiles,
hub.log).

Notes:
- The hub is started with `SYNUS_TRUST_PROXY=1` so each virtual client's `X-Forwarded-For` is its own IP; otherwise the
  per-IP login (10/15 min) and node-register (30/10 min) limiters would block the run.
- pprof is injected with `go build -overlay` (`overlay/zz_pprof.go.txt`); `engine-go` is never modified.
- On Windows the hub gets a short PATH (`-hub-short-path`) because its sqlite-vec probing calls `LoadLibrary` 8 times
  per new SQLite connection and each miss is very slow with a long PATH.
