#!/usr/bin/env python3
"""Dev TLS front for the test hub (stdlib only): terminates TLS on --listen (127.0.0.1 and ::1) and pipes
raw bytes to the plain-http hub on --upstream. Byte-level, so WebSockets (/api/node/link, /api/sync) just work.
The hub sees every client as 127.0.0.1, which is fine for a single-host smoke test.

  tls_proxy.py --port 8443 --upstream 127.0.0.1:18642 --cert hub.pem --key hub-key.pem
"""
import argparse
import socket
import ssl
import threading


def pipe(src, dst):
    try:
        while True:
            b = src.recv(65536)
            if not b:
                break
            dst.sendall(b)
    except OSError:
        pass
    finally:
        for s in (src, dst):
            try:
                s.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass


def handle(conn, ctx, upstream):
    try:
        tconn = ctx.wrap_socket(conn, server_side=True)
    except (ssl.SSLError, OSError):
        conn.close()
        return
    try:
        up = socket.create_connection(upstream, timeout=10)
        up.settimeout(None)
    except OSError:
        tconn.close()
        return
    threading.Thread(target=pipe, args=(up, tconn), daemon=True).start()
    pipe(tconn, up)
    tconn.close()
    up.close()


def serve(sock, ctx, upstream):
    while True:
        conn, _ = sock.accept()
        threading.Thread(target=handle, args=(conn, ctx, upstream), daemon=True).start()


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--port", type=int, required=True)
    ap.add_argument("--upstream", required=True, help="host:port of the plain-http hub")
    ap.add_argument("--cert", required=True)
    ap.add_argument("--key", required=True)
    a = ap.parse_args()
    host, port = a.upstream.rsplit(":", 1)
    upstream = (host, int(port))
    ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    ctx.load_cert_chain(a.cert, a.key)
    socks = []
    for fam, addr in ((socket.AF_INET, "127.0.0.1"), (socket.AF_INET6, "::1")):
        try:
            s = socket.socket(fam, socket.SOCK_STREAM)
            s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
            if fam == socket.AF_INET6:
                s.setsockopt(socket.IPPROTO_IPV6, socket.IPV6_V6ONLY, 1)
            s.bind((addr, a.port))
            s.listen(128)
            socks.append(s)
        except OSError as e:
            print("tls_proxy: cannot listen on [%s]:%d: %s" % (addr, a.port, e), flush=True)
    if not socks:
        raise SystemExit(1)
    print("tls_proxy: https on port %d -> http://%s" % (a.port, a.upstream), flush=True)
    for s in socks[1:]:
        threading.Thread(target=serve, args=(s, ctx, upstream), daemon=True).start()
    serve(socks[0], ctx, upstream)


if __name__ == "__main__":
    main()
