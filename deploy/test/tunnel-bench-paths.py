#!/usr/bin/env python3
"""The tunnel test over paths with the faults of a filtered network.

  sudo deploy/test/tunnel-bench-paths.py /path/to/manifold /path/to/bin-folder /path/to/pathimpair [path ...]

Two real panels run in two network namespaces joined by deploy/test/pathimpair, which delays,
loses, slows, cuts or blocks what crosses it, so no netem is needed. For each path the test
must name what the path does, rank the tunnels accordingly, and pick one that works on it; the
clean path is tested twice and must give the same first choice. Build pathimpair with
"go build ./deploy/test/pathimpair". Needs root, /dev/net/tun, iproute2, iptables and curl.
"""

import json
import os
import shutil
import subprocess
import sys
import tempfile
import time

ORIGIN, RELAY = "mfbporigin", "mfbprelay"
ADDR = {ORIGIN: "10.231.0.1", RELAY: "10.231.0.2"}
PORT = {ORIGIN: 20543, RELAY: 20544}
KEYS = os.environ.get(
    "BENCH_KEYS",
    "reverse:tcp reverse:tcpmux reverse:ws reverse:kcp reverse:quic reverse:udp l3:udp:server l3:quic:client",
).split()
PROFILE = os.environ.get("BENCH_PROFILE", "quick")

# What each path does, what the test must say of it, and what must hold of its results.
PATHS = {
    "clean": (["-delay", "20ms", "-rate", "200"], ["clean"], None),
    "loss": (["-delay", "20ms", "-rate", "200", "-loss", "0.03"], ["loss"], None),
    "per-flow": (["-delay", "20ms", "-rate", "200", "-flow-rate", "12"], ["perFlow"], "many_beat_one"),
    "udp-blocked": (["-delay", "20ms", "-rate", "200", "-drop", "17"], ["udpBlocked"], "udp_failed"),
    "cut": (["-delay", "20ms", "-rate", "100", "-cut-mb", "6"], ["cutsFlows"], "best_not_cut_unless_all"),
    "slowed": (["-delay", "20ms", "-rate", "100", "-slow-mb", "5", "-slow-rate", "3"], ["slowsFlows"], None),
    "narrow": (["-delay", "20ms", "-rate", "200", "-mtu", "1380"], ["narrowMtu"], "links_fit"),
}


def run(*args, check=True):
    p = subprocess.run(args, capture_output=True, text=True)
    if check and p.returncode != 0:
        raise SystemExit("%s: %s%s" % (" ".join(args), p.stdout, p.stderr))
    return p.stdout


class Panel:
    def __init__(self, ns, binary, bin_dir, work, relay):
        self.ns, self.jar, self.token = ns, os.path.join(work, ns + ".jar"), ""
        root = os.path.join(work, ns)
        for d in ("db", "log", "bin"):
            os.makedirs(os.path.join(root, d))
        for f in os.listdir(bin_dir):
            if f.startswith("backpack"):
                shutil.copy2(os.path.join(bin_dir, f), os.path.join(root, "bin", f))
        env = dict(
            os.environ,
            MANIFOLD_DB_FOLDER=root + "/db",
            MANIFOLD_LOG_FOLDER=root + "/log",
            MANIFOLD_BIN_FOLDER=root + "/bin",
            MANIFOLD_LOG_LEVEL="debug",
        )
        if relay:
            env["MANIFOLD_EDITION"] = "tunnel"
        self.base = "http://%s:%d/t" % (ADDR[ns], PORT[ns])
        subprocess.run(
            [binary, "setting", "-port", str(PORT[ns]), "-webBasePath", "/t/", "-username", "t", "-password", "t-pass-123"],
            env=env, check=True, capture_output=True,
        )
        self.log = open(os.path.join(work, ns + ".log"), "w")
        self.proc = subprocess.Popen(["ip", "netns", "exec", ns, binary], env=env, stdout=self.log, stderr=self.log)

    def curl(self, *args):
        p = subprocess.run(
            ["ip", "netns", "exec", self.ns, "curl", "-sS", "-m", "60", "-b", self.jar, "-c", self.jar, "-H", "X-CSRF-Token: " + self.token, *args],
            capture_output=True, text=True,
        )
        return p.stdout or "curl: " + p.stderr

    def login(self):
        said = ""
        for _ in range(60):
            try:
                self.token = json.loads(self.curl(self.base + "/csrf-token"))["obj"]
                said = self.curl("--data-urlencode", "username=t", "--data-urlencode", "password=t-pass-123", self.base + "/login")
                if json.loads(said)["success"]:
                    self.token = json.loads(self.curl(self.base + "/csrf-token"))["obj"]
                    return
            except (ValueError, KeyError):
                pass
            time.sleep(1)
        raise SystemExit("logging in to %s: %s" % (self.base, said[:300]))

    def api(self, method, path, body=None):
        args = ["-X", method, self.base + "/panel/api/tunnels/" + path]
        if body is not None:
            args = ["-H", "Content-Type: application/json", "-d", json.dumps(body)] + args
        raw = self.curl(*args)
        try:
            out = json.loads(raw)
        except ValueError:
            raise SystemExit("%s %s answered %r" % (method, path, raw[:300]))
        return out

    def must(self, method, path, body=None):
        out = self.api(method, path, body)
        if not out.get("success"):
            raise SystemExit("%s %s: %s" % (method, path, out))
        return out.get("obj")

    def stop(self):
        self.proc.terminate()
        self.proc.wait()
        self.log.close()


def firewall(ns):
    return sorted(l for l in run("ip", "netns", "exec", ns, "iptables-save").splitlines() if l.startswith("-A"))


def bench(origin, relay):
    link = relay.must("POST", "bench/link", {"role": "server", "url": relay.base + "/", "addr4": ADDR[RELAY], "minutes": 30, "allow": True})
    origin.must("POST", "bench/start", {"code": link["code"], "profile": PROFILE, "keys": KEYS, "addr4": ADDR[ORIGIN]})
    started, said = time.time(), ""
    while True:
        time.sleep(2)
        state = origin.must("GET", "bench/state")
        r = state.get("active")
        if not r:
            break
        line = "%s %s/%s, about %d s left" % (r["stage"], r["done"], r["total"], r["leftSeconds"])
        if r["stage"] != said:
            said = r["stage"]
            print("    %3d s: %s" % (time.time() - started, line), flush=True)
        if time.time() - started > 1800:
            raise SystemExit("the test did not end")
    return state["last"], time.time() - started


def show(r, took):
    p = r.get("path") or {}
    print("  %s in %d s, %d MiB (at most %d); findings %s" % (r["state"], took, r["bytes"] >> 20, r["maxBytes"] >> 20, r["findings"]))
    print("  path: tcp %s udp %s, %.1f ms, loss %s%%, mtu %s, one %.1f/%.1f of %.1f Mbps, long flow %s after %s s"
          % (p.get("tcp"), p.get("udp"), p.get("latencyMs", 0), p.get("loss"), p.get("mtu"), p.get("downMbps", 0), p.get("upMbps", 0),
             p.get("sumDownMbps", 0), p.get("hold", {}).get("state"), p.get("hold", {}).get("seconds")))
    for n, x in enumerate(r["results"], 1):
        h = x["hold"]
        print("  %2d %-15s %-7s %5.1f (%5.1f %5.1f) %s x%d +-%2.0f%% tcp %6.1f/%6.1f load %6.1f/%6.1f %5.1fms udp %6.1f/%6.1f loss %.1f mtu %s hold %s %s idle %s back %s ms %s"
              % (n, x["key"], x["state"], x["score"], x["tcpScore"], x["udpScore"], "est " if x.get("estimated") else x["stage"], x["rounds"], x["spread"],
                 x["downMbps"], x["upMbps"], x["loadDownMbps"], x["loadUpMbps"], x["latencyMs"], x["udpDownMbps"], x["udpUpMbps"], x["udpLoss"],
                 x.get("mtu", 0), h.get("state", "-"), h.get("seconds", ""), h.get("idle", "-"), h.get("reconnectMs", "-"),
                 (x.get("reason") or "") + " " + (x.get("error") or x.get("warning") or "")[:90]))
    for x in r["tuning"]:
        print("     tried %-13s %s: %.1f%s" % (x["key"], {k: x[k] for k in ("mtu", "preset", "encryption", "stripe", "fecData") if x.get(k)}, x["score"], " (kept)" if x.get("tuned") else ""))
    if r["notes"]:
        print("  notes: %s" % r["notes"])


def problems_of(r, want, rule):
    out = []
    if r["state"] != "done" or not r.get("best"):
        return ["the test ended %s: %s" % (r["state"], r.get("error"))]
    for f in want:
        if f not in r["findings"]:
            out.append("the test did not find %r but %r" % (f, r["findings"]))
    if want != ["clean"] and "clean" in r["findings"]:
        out.append("the path reads as clean")
    rows = {x["key"]: x for x in r["results"]}
    ok = [x for x in r["results"] if x["state"] == "ok"]
    if ok != r["results"][: len(ok)] or [x["score"] for x in ok] != sorted((x["score"] for x in ok), reverse=True):
        out.append("the list is not in order of its scores")
    best = rows[r["best"]["key"]]
    if best is not r["results"][0] and best != r["results"][0]:
        out.append("%s is recommended but %s is listed first" % (best["key"], r["results"][0]["key"]))
    if best["stage"] != "full" or not best["hold"].get("state"):
        out.append("the recommendation was not measured in full and held: %s" % best)
    udp = [k for k in rows if k in ("reverse:kcp", "reverse:quic", "reverse:udp", "l3:udp:server", "l3:udp:client", "l3:quic:server", "l3:quic:client")]
    if rule == "udp_failed":
        out += ["%s worked over a path without UDP" % k for k in udp if rows[k]["state"] == "ok"]
    if rule == "many_beat_one" and "reverse:tcp" in rows and "reverse:tcpmux" in rows:
        if rows["reverse:tcp"]["loadDownMbps"] < 1.5 * rows["reverse:tcp"]["downMbps"]:
            out.append("tcp under load carried no more than one stream: %s" % rows["reverse:tcp"])
    if rule == "best_not_cut_unless_all" and best["hold"]["state"] == "cut":
        lasting = [x["key"] for x in ok if x["hold"].get("state") == "ok"]
        if lasting:
            out.append("%s is recommended though it is cut and %s lasts" % (best["key"], lasting))
    if rule == "links_fit":
        out += ["%s ended with MTU %s on a path of 1380" % (x["key"], x.get("mtu")) for x in ok if x["kind"] == "l3" and x.get("mtu", 0) > 1360]
    return out


def main():
    if len(sys.argv) < 4 or os.geteuid() != 0:
        raise SystemExit(__doc__)
    binary, bin_dir, impair = (os.path.realpath(a) for a in sys.argv[1:4])
    names = sys.argv[4:] or ["clean", "clean"] + [n for n in PATHS if n != "clean"]
    work = tempfile.mkdtemp(prefix="mfbp.")
    panels, path, failures, first = [], None, [], {}
    try:
        for ns in (ORIGIN, RELAY):
            run("ip", "netns", "del", ns, check=False)
            run("ip", "netns", "add", ns)
            run("ip", "-n", ns, "link", "set", "lo", "up")
        origin, relay = Panel(ORIGIN, binary, bin_dir, work, False), Panel(RELAY, binary, bin_dir, work, True)
        panels = [origin, relay]
        for name in names:
            flags, want, rule = PATHS[name]
            print("== %s: %s" % (name, " ".join(flags)), flush=True)
            path = subprocess.Popen(
                [impair, "-a", ORIGIN, "-b", RELAY, "-addr-a", ADDR[ORIGIN] + "/24", "-addr-b", ADDR[RELAY] + "/24", *flags],
                stdout=subprocess.PIPE, text=True,
            )
            path.stdout.readline()
            for p in panels:
                if not p.token:
                    p.login()
            before = [firewall(ns) for ns in ADDR]
            r, took = bench(origin, relay)
            show(r, took)
            bad = problems_of(r, want, rule)
            time.sleep(3)
            for ns, rules in zip(ADDR, before):
                if firewall(ns) != rules:
                    bad.append("firewall rules left in %s: %s" % (ns, [l for l in firewall(ns) if l not in rules]))
            if r.get("best"):
                if name in first and first[name] != r["best"]["key"]:
                    bad.append("the same path gave %s the first time and %s now" % (first[name], r["best"]["key"]))
                first.setdefault(name, r["best"]["key"])
            left = run("pgrep", "-af", "tunnel-test", check=False)
            if work in left:
                bad.append("the test left processes behind: " + left)
            print("  %s" % ("FAIL: " + "; ".join(bad) if bad else "as expected"), flush=True)
            failures += ["%s: %s" % (name, b) for b in bad]
            path.terminate()
            path.wait()
            path = None
    finally:
        if path:
            path.kill()
        for p in panels:
            p.stop()
        for ns in (ORIGIN, RELAY):
            run("ip", "netns", "del", ns, check=False)
        if os.environ.get("KEEP_LOG") and panels:
            for p in panels:
                shutil.copy(os.path.join(work, p.ns + ".log"), "/tmp/tunnel-bench-%s.log" % p.ns)
        shutil.rmtree(work, ignore_errors=True)
    if failures:
        raise SystemExit("FAIL\n" + "\n".join(failures))
    print("== the test told every path apart")


if __name__ == "__main__":
    main()
