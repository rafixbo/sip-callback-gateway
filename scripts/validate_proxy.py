#!/usr/bin/env python3
"""
validate_proxy.py — SOCKS5 proxy ping + connectivity validation.
Used by the panel BEFORE saving a proxy: user adds SOCKS host/port/user/pass,
panel runs this, shows PASS/FAIL with latency + egress IP.

Checks, in order (fail fast, each with timeout):
  1. ICMP ping to proxy host itself (system `ping -c 3`) -> avg ms, packet loss
  2. TCP connect to proxy host:port -> ms
  3. SOCKS5 handshake (+ auth if user/pass) -> OK/FAIL
  4. SOCKS5 CONNECT to api.ipify.org:443 -> fetch egress IP through proxy -> ms
     (proves TCP traffic really goes via proxy; egress IP must differ from direct IP
      unless proxy is on same network)
  5. SOCKS5 UDP ASSOCIATE probe (needed for SIP 5060/UDP + RTP) -> SUPPORTED / NOT SUPPORTED
     (many cheap SOCKS proxies block UDP — then SIP audio will fail, use Tailscale exit-node instead)

Usage:
  python3 scripts/validate_proxy.py --host 1.2.3.4 --port 1080 [--user u --pass p] [--sip-host sip.provider.com]
  Exit 0 = usable (TCP ok), exit 2 = unusable. Prints JSON.
"""
import argparse, json, socket, struct, subprocess, sys, time, re

def ping_host(host, count=3, timeout=5):
    try:
        r = subprocess.run(["ping", "-c", str(count), "-W", "2", host],
                           capture_output=True, text=True, timeout=timeout + 5)
        out = r.stdout or ""
        m = re.search(r"(\d+)% packet loss", out)
        loss = int(m.group(1)) if m else 100
        m2 = re.search(r"rtt min/avg/max/mdev = [\d.]+/([\d.]+)/", out)
        avg = float(m2.group(1)) if m2 else None
        return {"ok": loss < 100, "loss_pct": loss, "avg_ms": avg, "raw": out.strip().splitlines()[-1] if out else ""}
    except Exception as e:
        return {"ok": False, "loss_pct": 100, "avg_ms": None, "error": str(e)}

def tcp_connect(host, port, timeout=5):
    t0 = time.time()
    try:
        s = socket.create_connection((host, port), timeout=timeout)
        s.close()
        return {"ok": True, "ms": round((time.time() - t0) * 1000, 1)}
    except Exception as e:
        return {"ok": False, "ms": None, "error": str(e)}

def socks5_connect(proxy_host, proxy_port, user, password, dest_host, dest_port, timeout=8):
    """SOCKS5 CONNECT, returns (socket, ms) or raises."""
    t0 = time.time()
    s = socket.create_connection((proxy_host, proxy_port), timeout=timeout)
    try:
        if user:
            s.sendall(b"\x05\x02\x00\x02")  # no-auth + user/pass
        else:
            s.sendall(b"\x05\x01\x00")
        resp = s.recv(2)
        if len(resp) < 2 or resp[0] != 5:
            raise RuntimeError(f"bad greeting reply {resp!r}")
        if resp[1] == 2:  # user/pass auth
            u, p = user.encode(), password.encode()
            s.sendall(b"\x01" + bytes([len(u)]) + u + bytes([len(p)]) + p)
            a = s.recv(2)
            if len(a) < 2 or a[1] != 0:
                raise RuntimeError("SOCKS5 auth failed (wrong user/pass?)")
        elif resp[1] != 0:
            raise RuntimeError(f"SOCKS5 no acceptable auth method ({resp[1]})")
        # CONNECT, domain-name address type
        h = dest_host.encode()
        s.sendall(b"\x05\x01\x00\x03" + bytes([len(h)]) + h + struct.pack(">H", dest_port))
        r = s.recv(10)
        if len(r) < 4 or r[1] != 0:
            raise RuntimeError(f"SOCKS5 CONNECT rejected, rep={r[1] if len(r) > 1 else '?'}")
        return s, round((time.time() - t0) * 1000, 1)
    except Exception:
        try: s.close()
        except Exception: pass
        raise

def egress_via_proxy(proxy_host, proxy_port, user, password, timeout=10):
    """GET https://api.ipify.org via SOCKS5 CONNECT to api.ipify.org:443 is TLS;
    simpler: CONNECT to api.ipify.org:80 and do plain HTTP."""
    t0 = time.time()
    s, ms = socks5_connect(proxy_host, proxy_port, user, password, "api.ipify.org", 80, timeout)
    try:
        s.settimeout(timeout)
        s.sendall(b"GET / HTTP/1.0\r\nHost: api.ipify.org\r\n\r\n")
        data = b""
        while True:
            chunk = s.recv(4096)
            if not chunk: break
            data += chunk
            if len(data) > 4096: break
        body = data.split(b"\r\n\r\n", 1)[-1].decode(errors="ignore").strip()
        ip = body.splitlines()[0].strip() if body else ""
        if not re.match(r"^\d+\.\d+\.\d+\.\d+$", ip):
            raise RuntimeError(f"unexpected egress reply {body[:80]!r}")
        return {"ok": True, "egress_ip": ip, "ms": round((time.time() - t0) * 1000, 1)}
    finally:
        s.close()

def udp_associate_probe(proxy_host, proxy_port, user, password, timeout=6):
    """Try SOCKS5 UDP ASSOCIATE. Returns supported True/False (not fatal if False)."""
    try:
        s = socket.create_connection((proxy_host, proxy_port), timeout=timeout)
        try:
            s.sendall(b"\x05\x01\x00" if not user else b"\x05\x02\x00\x02")
            resp = s.recv(2)
            if len(resp) < 2 or resp[0] != 5: return {"supported": False, "error": "bad greeting"}
            if resp[1] == 2 and user:
                u, p = user.encode(), password.encode()
                s.sendall(b"\x01" + bytes([len(u)]) + u + bytes([len(p)]) + p)
                a = s.recv(2)
                if len(a) < 2 or a[1] != 0: return {"supported": False, "error": "auth failed"}
            s.sendall(b"\x05\x03\x00\x01\x00\x00\x00\x00\x00\x00")
            r = s.recv(10)
            if len(r) < 4: return {"supported": False, "error": "no reply"}
            return {"supported": r[1] == 0, "rep": r[1] if len(r) > 1 else None}
        finally:
            s.close()
    except Exception as e:
        return {"supported": False, "error": str(e)}

def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--host", required=True); ap.add_argument("--port", type=int, default=1080)
    ap.add_argument("--user", default=""); ap.add_argument("--pass", dest="password", default="")
    ap.add_argument("--sip-host", default="")
    args = ap.parse_args()
    result = {"host": args.host, "port": args.port}
    result["ping"] = ping_host(args.host)
    result["tcp"] = tcp_connect(args.host, args.port)
    if not result["tcp"]["ok"]:
        result["verdict"] = "FAIL"
        result["reason"] = f"TCP connect to {args.host}:{args.port} failed: {result['tcp'].get('error')}"
        print(json.dumps(result, indent=2)); return 2
    try:
        eg = egress_via_proxy(args.host, args.port, args.user, args.password)
        result["socks5_connect"] = {"ok": True, "ms": eg["ms"]}
        result["egress"] = eg
    except Exception as e:
        result["socks5_connect"] = {"ok": False, "error": str(e)}
        result["verdict"] = "FAIL"
        result["reason"] = f"SOCKS5 CONNECT failed: {e}"
        print(json.dumps(result, indent=2)); return 2
    result["udp_associate"] = udp_associate_probe(args.host, args.port, args.user, args.password)
    # direct IP for comparison
    try:
        import urllib.request
        direct = urllib.request.urlopen("https://api.ipify.org", timeout=8).read().decode().strip()
        result["direct_ip"] = direct
        result["egress_differs"] = (direct != result["egress"]["egress_ip"])
    except Exception as e:
        result["direct_ip"] = None; result["egress_differs"] = None
    if args.sip_host:
        # TCP check to SIP host via proxy (SIP signalling is UDP, but reachability via proxy matters)
        try:
            s, ms = socks5_connect(args.host, args.port, args.user, args.password, args.sip_host, 5060, timeout=6)
            s.close(); result["sip_host_via_proxy"] = {"ok": True, "ms": ms}
        except Exception as e:
            result["sip_host_via_proxy"] = {"ok": False, "error": str(e)}
    udp_ok = result["udp_associate"].get("supported")
    result["verdict"] = "PASS" if udp_ok else "PASS_TCP_ONLY"
    result["reason"] = ("Proxy OK — TCP + egress IP verified, UDP ASSOCIATE supported: SIP + audio will go via proxy."
                        if udp_ok else
                        "Proxy OK for TCP, but UDP ASSOCIATE NOT supported — SIP signalling/audio may fail via this proxy. Use Tailscale exit-node mode for SIP, or a SOCKS proxy with UDP support.")
    print(json.dumps(result, indent=2))
    return 0

if __name__ == "__main__":
    sys.exit(main())
