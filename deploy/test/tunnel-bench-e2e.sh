#!/usr/bin/env bash
# End-to-end check of the tunnel test: two real panels, each the other's peer, build
# every kind of tunnel between them and measure it, as an admin runs it from the pages.
# Every result that worked is then made a tunnel, by the link's leave, by pairing code or by
# the relay the panel manages, and has to carry a file and datagrams through a forwarded port.
#
#   sudo deploy/test/tunnel-bench-e2e.sh /path/to/manifold /path/to/bin-folder
#
# The origin is the panel the library starts on this host, or the installed service
# with PANEL_URL; the relay is a second panel, the relay edition, in the client
# namespace behind a firewall that turns away what it did not ask for, as ufw does.
# The bin folder must hold backpack-linux-<arch>. Needs root, iproute2, iptables,
# curl and python3; it uses port 20542 and the 129 ports the test link names besides the library's.
set -euo pipefail

BIN="$(readlink -f "${1:?usage: tunnel-bench-e2e.sh /path/to/manifold /path/to/bin-folder}")"
BIN_DIR="$(readlink -f "${2:?usage: tunnel-bench-e2e.sh /path/to/manifold /path/to/bin-folder}")"
XRAY_DIR="$BIN_DIR"
ENGINE_LOG_WORD=tunnel
# shellcheck source=deploy/test/vpn-e2e-lib.sh
source "$(dirname "$0")/vpn-e2e-lib.sh"

RELAY_ADDR=192.168.251.2
RELAY_ADDR6=fd4d:e2e::2
RELAY_PORT=20542
RELAY_BASE="http://${RELAY_ADDR}:${RELAY_PORT}/relay"
RELAY_JAR="$WORK/relay-cookies"
RELAY_TOKEN=""
RELAY_PID=""
ARCH="$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')"
# Every shape of tunnel the test builds. A server listens for pck and sni only on its default route,
# which on this host is not the one between the two panels, so the relay is the one to listen.
KEYS='"reverse:tcpmux","reverse:ws","reverse:udp","reverse:pck","l3:xdi:client","l3:awg:client"'
# A kernel without GRE, IPIP and SIT, as in some containers, can say so with EXPECT_KERNEL_LINKS=0.
if [ "${EXPECT_KERNEL_LINKS:-1}" = 1 ]; then
    KEYS='"gre","ipip","sit","gretap",'"$KEYS"
fi
KEYS="[$KEYS]"

# The ports the created tunnels forward, one each, to the same port of a server here that
# answers TCP with a file and UDP with what it was sent.
FIRST_FORWARD=18461
FORWARDS=20
NEXT_FORWARD=$FIRST_FORWARD
FILES_PID=""
CREATED=()

engine_cleanup() {
    if [ -n "$FILES_PID" ]; then
        kill "$FILES_PID" 2>/dev/null || true
    fi
    # The installed service outlives the script, so the ends made on it go again.
    for id in "${CREATED[@]}"; do
        api POST "/panel/api/tunnels/del/$id" >/dev/null 2>&1 || true
    done
    if [ -n "$RELAY_PID" ]; then
        kill "$RELAY_PID" 2>/dev/null || true
        wait "$RELAY_PID" 2>/dev/null || true
    fi
    if [ -f "$WORK/relay.log" ] && [ "${KEEP_LOG:-}" = 1 ]; then
        cp "$WORK/relay.log" /tmp/tunnel-bench-relay.log
    fi
}

# relay_api METHOD PATH [JSON]: call the relay panel's API.
relay_api() {
    local method="$1" path="$2" body="${3:-}"
    if [ -n "$body" ]; then
        curl -fsS -b "$RELAY_JAR" -c "$RELAY_JAR" -X "$method" -H "X-CSRF-Token: $RELAY_TOKEN" \
            -H 'Content-Type: application/json' -d "$body" "$RELAY_BASE$path"
    else
        curl -fsS -b "$RELAY_JAR" -c "$RELAY_JAR" -X "$method" -H "X-CSRF-Token: $RELAY_TOKEN" "$RELAY_BASE$path"
    fi
}

relay_fail() {
    echo "--- last relay panel warnings and errors" >&2
    grep -E "WARNING|ERROR" "$WORK/relay.log" | tail -n 25 >&2 || true
    echo "--- last lines of the relay panel's log" >&2
    tail -n 60 "$WORK/relay.log" >&2 || true
    fail "$@"
}

start_relay() {
    local user=relay password=relay-pass-123 dir="$WORK/relay"
    mkdir -p "$dir/db" "$dir/log" "$dir/bin"
    cp "$BIN_DIR/backpack-linux-$ARCH" "$BIN_DIR/backpack2-linux-$ARCH" "$dir/bin/"
    local env=(env MANIFOLD_DB_FOLDER="$dir/db" MANIFOLD_LOG_FOLDER="$dir/log" MANIFOLD_BIN_FOLDER="$dir/bin"
        MANIFOLD_EDITION=tunnel MANIFOLD_LOG_LEVEL=debug)
    "${env[@]}" "$BIN" setting -port "$RELAY_PORT" -webBasePath /relay/ -username "$user" -password "$password" >/dev/null
    # The relay answers its panel port, the ports its admin opened for users and what it asked
    # for; the test and the tunnels must open the rest.
    for tool in iptables ip6tables; do
        ip netns exec "$CLIENT_NS" "$tool" -A INPUT -i lo -j ACCEPT
        ip netns exec "$CLIENT_NS" "$tool" -A INPUT -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT
        ip netns exec "$CLIENT_NS" "$tool" -A INPUT -p tcp --dport "$RELAY_PORT" -j ACCEPT
        for proto in tcp udp; do
            ip netns exec "$CLIENT_NS" "$tool" -A INPUT -p "$proto" --dport "$FIRST_FORWARD:$((FIRST_FORWARD + FORWARDS - 1))" -j ACCEPT
        done
        ip netns exec "$CLIENT_NS" "$tool" -P INPUT DROP
    done
    ip netns exec "$CLIENT_NS" "${env[@]}" "$BIN" >"$WORK/relay.log" 2>&1 &
    RELAY_PID=$!
    wait_until 40 "the relay panel to answer" curl -fsS -o /dev/null "$RELAY_BASE/csrf-token"
    RELAY_TOKEN="$(field "$(curl -fsS -c "$RELAY_JAR" "$RELAY_BASE/csrf-token")" 'r["obj"]')"
    must_succeed "$(curl -fsS -b "$RELAY_JAR" -c "$RELAY_JAR" -H "X-CSRF-Token: $RELAY_TOKEN" \
        --data-urlencode "username=$user" --data-urlencode "password=$password" "$RELAY_BASE/login")" "relay login"
    RELAY_TOKEN="$(field "$(curl -fsS -b "$RELAY_JAR" -c "$RELAY_JAR" "$RELAY_BASE/csrf-token")" 'r["obj"]')"
}

test_finished() {
    local state
    state="$(api GET /panel/api/tunnels/bench/state)"
    [ "$(field "$state" 'r["obj"].get("active") is None and r["obj"].get("last") is not None')" = "True" ]
}

# create API_FUNCTION RESULT_KEY OTHER PORT [RELAY_ID]: make a tunnel from a result of the test,
# as its "Create tunnel" button does, forwarding PORT, and print the panel's answer.
create() {
    "$1" POST /panel/api/tunnels/bench/create "$(python3 - "$test_id" "$2" "$3" "$4" "${5:-0}" <<'PY'
import json, sys
bench, key, other, port, relay = sys.argv[1:]
ports = port + ("/udp" if key == "reverse:udp" else "/both")
print(json.dumps({"id": bench, "key": key, "name": "from-test-" + port, "forwardsText": ports, "other": other, "relayId": int(relay)}))
PY
)"
}

# as_measured REPORT CREATED KEY: the tunnel has the settings its result was measured with.
as_measured() {
    python3 - "$1" "$2" "$3" <<'PY'
import json, sys
report, made, key = json.loads(sys.argv[1])["obj"]["last"], json.loads(sys.argv[2])["obj"], sys.argv[3]
won = next(x for x in report["results"] if x["key"] == key)
s = made["tunnel"]["settings"]
for name in ("mtu", "preset", "encryption", "stripe", "fecData", "fecParity"):
    if won.get(name) and s.get(name) != won[name]:
        sys.exit("%s: measured with %s %r, created with %r" % (key, name, won[name], s.get(name)))
PY
}

both_ends_up() {
    [ "$(field "$(api GET "/panel/api/tunnels/bench/created/$1")" \
        '(r["obj"].get("local") or {}).get("state") == "up" and (r["obj"].get("remote") or {}).get("state") == "up"')" = "True" ]
}

end_up() {
    [ "$(field "$("$1" GET /panel/api/tunnels/status)" "any(x['id'] == $2 and x['state'] == 'up' for x in r['obj'])")" = "True" ]
}

# carries PORT KEY: a user who connects to the relay's port gets the file whole, unless the
# kind carries UDP alone, and every datagram back. SIT carries users who come over IPv6.
carries() {
    local relay="$RELAY_ADDR" url="http://${RELAY_ADDR}:$1/file"
    if [ "$2" = sit ]; then
        relay="$RELAY_ADDR6" url="http://[${RELAY_ADDR6}]:$1/file"
    fi
    if [ "$2" != reverse:udp ]; then
        curl -fsS -g -m 60 -o "$WORK/got" "$url" || return 1
        cmp -s "$WORK/files/file" "$WORK/got" || return 1
    fi
    python3 - "$relay" "$1" <<'PY'
import os, socket, sys
s = socket.socket(socket.AF_INET6 if ":" in sys.argv[1] else socket.AF_INET, socket.SOCK_DGRAM)
s.settimeout(1)
s.connect((sys.argv[1], int(sys.argv[2])))
for size in (40, 500, 1100) * 5:
    sent = os.urandom(size)
    for _ in range(3):
        try:
            s.send(sent)
            if s.recv(2048) == sent:
                break
        except OSError:
            continue
    else:
        sys.exit("a datagram of %d bytes did not come back" % size)
PY
}

peer_status() {
    curl -s -o /dev/null -w '%{http_code}' -X POST -H "Authorization: Bearer $inv_token" \
        -H 'Content-Type: application/json' -d '{}' "$RELAY_BASE/panel/api/tunnels/bench/peer/$1"
}

no_test_links() {
    ! ip -o link show | grep -q ': mfx[0-9]' && ! ip netns exec "$CLIENT_NS" ip -o link show | grep -q ': mfx[0-9]'
}

log "network"
network
log "panels"
start_panel
start_relay

log "the relay makes a test link"
link="$(relay_api POST /panel/api/tunnels/bench/link \
    "{\"role\":\"server\",\"url\":\"${RELAY_BASE}/\",\"addr4\":\"${RELAY_ADDR}\",\"minutes\":30,\"allow\":true}")"
must_succeed "$link" "making the test link"
code="$(field "$link" 'r["obj"]["code"]')"
port="$(field "$link" 'r["obj"]["port"]')"
[ "$(field "$(relay_api GET /panel/api/tunnels/bench/state)" 'r["obj"]["link"]["code"]')" = "$code" ] ||
    relay_fail "the relay does not show its link waiting"

log "the origin runs it"
started="$(api POST /panel/api/tunnels/bench/start "$(python3 - "$code" "$KEYS" <<'PY'
import json, sys
print(json.dumps({"code": sys.argv[1], "profile": "quick", "keys": json.loads(sys.argv[2]), "addr4": "192.168.251.1"}))
PY
)")"
must_succeed "$started" "starting the test"
wait_until 30 "the relay to take part" \
    sh -c "curl -fsS -b '$RELAY_JAR' '$RELAY_BASE/panel/api/tunnels/bench/state' | grep -q '\"state\":\"running\"'"
wait_until 900 "the test to finish" test_finished

report="$(api GET /panel/api/tunnels/bench/state)"
python3 - "$report" <<'PY' || relay_fail "the origin's report is not what the test should give"
import json, sys
r = json.loads(sys.argv[1])["obj"]["last"]
results = {x["key"]: x for x in r["results"]}
for key, x in sorted(results.items()):
    hold = x["hold"]
    print("  %-16s %-7s tcp %-5s %7.1f/%7.1f  udp %-5s %7.1f/%7.1f  score %5.1f  %s x%d +-%.0f%%  held %s, idle %s, back after %s ms  %s" % (
        key, x["state"], x["tcp"], x["downMbps"], x["upMbps"], x["udp"], x["udpDownMbps"], x["udpUpMbps"],
        x["score"], x["stage"], x["rounds"], x["spread"], hold.get("state", "-"), hold.get("idle", "-"), hold.get("reconnectMs", "-"),
        x.get("error") or x.get("warning") or hold.get("error") or ""))
problems = []
for key, x in results.items():
    # Nothing between these two servers cuts or slows a flow.
    if x["hold"].get("state") in ("cut", "slowed") or x["hold"].get("idle") == "dead" or x["hold"].get("reconnectMs", 0) < 0:
        problems.append("%s did not last: %r" % (key, x["hold"]))
order = [x["score"] for x in r["results"]]
if order != sorted(order, reverse=True):
    problems.append("the list is not ranked by score: %r" % order)
if not r.get("path") or not r["path"]["tcp"] or not r["path"]["udp"]:
    problems.append("the bare path was not measured: %r" % (r.get("path"),))
if r["bytes"] > r["maxBytes"]:
    problems.append("%d bytes moved, more than the %d stated before the start" % (r["bytes"], r["maxBytes"]))
first = r["results"][0]
if first["kind"] == "sit":
    problems.append("SIT, which no user on IPv4 comes through, is first")
if first["stage"] != "full" or first["rounds"] < 2 or first["hold"].get("state") != "ok":
    problems.append("the first in the list was not measured in rounds and held: %r" % (first,))
if r["state"] != "done" or not r["initiator"] or r["role"] != "client":
    problems.append("state %s, initiator %s, role %s, error %r" % (r["state"], r["initiator"], r["role"], r.get("error")))
for key, x in results.items():
    want_tcp = key != "reverse:udp"
    if x["state"] != "ok" or x["tcp"] != want_tcp or not x["udp"]:
        problems.append("%s: %s tcp=%s udp=%s (%s)" % (key, x["state"], x["tcp"], x["udp"], x.get("error") or x.get("warning")))
best = r.get("best")
if not best or results.get(best["key"], {}).get("stage") != "full":
    problems.append("no recommendation measured in full: %r" % (best,))
# The panel's end dials the relay, unless the relay dials a layer-3 tunnel itself.
if best:
    want = "" if best["kind"] == "l3" and best.get("dialer") == "server" else "192.168.251.2"
    if (best.get("remoteAddr") or "") != want:
        problems.append("the recommendation dials %r, want %r" % (best.get("remoteAddr"), want))
if not r.get("bestUdp") or r["bytes"] <= 0:
    problems.append("no UDP pick or no data moved")
print("  best %s (mtu %s), tcp %s, udp %s, %d MiB moved" % (
    best and best["key"], best and best.get("mtu"), (r.get("bestTcp") or {}).get("key"),
    (r.get("bestUdp") or {}).get("key"), r["bytes"] >> 20))
if problems:
    sys.exit("\n".join(problems))
PY

log "the relay holds the same outcome, and nothing of the test is left on either server"
wait_until 30 "the relay to finish its side" \
    sh -c "curl -fsS -b '$RELAY_JAR' '$RELAY_BASE/panel/api/tunnels/bench/history' | grep -q '\"state\":\"done\"'"
relay_history="$(relay_api GET /panel/api/tunnels/bench/history)"
[ "$(field "$relay_history" 'len(r["obj"]) == 1 and not r["obj"][0]["initiator"] and r["obj"][0]["side"] == "server"')" = "True" ] ||
    relay_fail "the relay's history: $relay_history"
origin_best="$(field "$report" 'r["obj"]["last"]["best"]["key"]')"
[ "$(field "$relay_history" 'r["obj"][0]["best"]')" = "$origin_best" ] || relay_fail "the relay's pick differs: $relay_history"
wait_until 20 "the test interfaces to go" no_test_links
if ip netns exec "$CLIENT_NS" iptables -S INPUT | grep -q 'manifold:bench' || iptables -S INPUT | grep -q 'manifold:bench'; then
    relay_fail "a firewall still lets the test in: $(ip netns exec "$CLIENT_NS" iptables -S INPUT | grep manifold)"
fi
if pgrep -af "backpack2?-linux-$ARCH" | grep -q tunnel-test; then
    relay_fail "a BackPack process of the test still runs: $(pgrep -af "backpack2?-linux-$ARCH" | grep tunnel-test)"
fi
inv_token="$(python3 - "$code" <<'PY'
import base64, json, sys
body = sys.argv[1].split("://", 1)[1]
print(json.loads(base64.urlsafe_b64decode(body + "=" * (-len(body) % 4)))["token"])
PY
)"
# The leave lets the other server make its end of a result, and take no part in another test.
for op in hello end task report close; do
    status="$(peer_status "$op")"
    [ "$status" = 410 ] || relay_fail "after the test the link's credential still does $op on the relay: $status"
done

log "tunnels are created from the results, and each carries a file and datagrams"
test_id="$(field "$report" 'r["obj"]["last"]["id"]')"
mkdir -p "$WORK/files"
head -c 4000000 /dev/urandom >"$WORK/files/file"
python3 - "$WORK/files" "$FIRST_FORWARD" "$FORWARDS" <<'PY' &
import functools, http.server, socket, sys, threading
handler = functools.partial(http.server.SimpleHTTPRequestHandler, directory=sys.argv[1])
handler.func.log_message = lambda *a: None

# Both families, where the kernel has both.
try:
    socket.create_server(("::", 0), family=socket.AF_INET6).close()
    family, everywhere = socket.AF_INET6, "::"
except OSError:
    family, everywhere = socket.AF_INET, "0.0.0.0"

def bind(s, port):
    if family == socket.AF_INET6:
        s.setsockopt(socket.IPPROTO_IPV6, socket.IPV6_V6ONLY, 0)
    s.bind((everywhere, port))

class Server(http.server.ThreadingHTTPServer):
    address_family = family

    def server_bind(self):
        bind(self.socket, self.server_address[1])
        self.server_name, self.server_port = "e2e", self.server_address[1]

def echo(port):
    s = socket.socket(family, socket.SOCK_DGRAM)
    bind(s, port)
    while True:
        data, back = s.recvfrom(2048)
        s.sendto(data, back)

for port in range(int(sys.argv[2]), int(sys.argv[2]) + int(sys.argv[3])):
    server = Server((everywhere, port), handler)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    threading.Thread(target=echo, args=(port,), daemon=True).start()
threading.Event().wait()
PY
FILES_PID=$!
# The users of a SIT tunnel come over IPv6; the test itself ran without any here.
if [ "${EXPECT_KERNEL_LINKS:-1}" = 1 ]; then
    sysctl -qw net.ipv6.conf.mfe2ec0.disable_ipv6=0
    ip netns exec "$CLIENT_NS" sysctl -qw net.ipv6.conf.mfe2ec1.disable_ipv6=0
    ip netns exec "$CLIENT_NS" ip6tables -I INPUT -p ipv6-icmp -j ACCEPT
    ip -6 addr add fd4d:e2e::1/64 dev mfe2ec0 nodad
    ip netns exec "$CLIENT_NS" ip -6 addr add "${RELAY_ADDR6}/64" dev mfe2ec1 nodad
fi

# The first of the list, then a kind of its own network interface, by the leave the link gave.
second=l3:awg:client
if [ "${EXPECT_KERNEL_LINKS:-1}" = 1 ]; then
    second=gre
fi
for key in "$origin_best" "$second"; do
    port=$NEXT_FORWARD NEXT_FORWARD=$((NEXT_FORWARD + 1))
    made="$(create api "$key" link "$port")"
    must_succeed "$made" "creating $key from the test"
    id="$(field "$made" 'r["obj"]["tunnel"]["id"]')"
    CREATED+=("$id")
    as_measured "$report" "$made" "$key" || relay_fail "the tunnel is not the one measured"
    wait_until 60 "both ends of the created $key to come up" both_ends_up "$id"
    wait_until 20 "the created $key to carry both" carries "$port" "$key"
    echo "  $key, by the link's leave: up on both servers and carrying"
done

# From the other server's copy of the report, and by hand: a pairing code taken to the panel.
port=$NEXT_FORWARD NEXT_FORWARD=$((NEXT_FORWARD + 1))
made="$(create relay_api l3:awg:client code "$port")"
must_succeed "$made" "creating a tunnel from the relay's history"
relay_end="$(field "$made" 'r["obj"]["tunnel"]["id"]')"
imported="$(curl -fsS -b "$JAR" -c "$JAR" -H "X-CSRF-Token: $TOKEN" \
    --data-urlencode "code=$(field "$made" 'r["obj"]["code"]')" "$BASE/panel/api/tunnels/import")"
must_succeed "$imported" "importing the pairing code"
id="$(field "$imported" 'r["obj"]["id"]')"
CREATED+=("$id")
wait_until 60 "the relay's end to come up" end_up relay_api "$relay_end"
wait_until 60 "the panel's end to come up" end_up api "$id"
wait_until 20 "the tunnel made by pairing code to carry both" carries "$port" l3:awg:client
echo "  l3:awg:client, from the relay by pairing code: up on both servers and carrying"

log "the relay takes its leave back"
must_succeed "$(relay_api POST /panel/api/tunnels/bench/cancel)" "taking the leave back"
status="$(peer_status created)"
[ "$status" = 401 ] || relay_fail "the spent link's credential still reaches the relay: $status"
refused="$(create api "$origin_best" link 18464)"
[ "$(field "$refused" 'r["success"]')" = "False" ] || relay_fail "a tunnel was made on the relay without its leave: $refused"

# The kernel has room for one IPIP or SIT link between two servers, so the first ones go.
for id in "${CREATED[@]}"; do
    must_succeed "$(api POST "/panel/api/tunnels/del/$id")" "deleting tunnel $id"
done
CREATED=()
for id in $(field "$(relay_api GET /panel/api/tunnels/list)" '" ".join(str(x["id"]) for x in r["obj"])'); do
    must_succeed "$(relay_api POST "/panel/api/tunnels/del/$id")" "deleting the relay's tunnel $id"
done

log "the panel manages the relay, and every result that worked is made a tunnel there"
token="$(field "$(relay_api POST /panel/api/setting/apiTokens/create '{"name":"e2e","scope":"tunnel"}')" 'r["obj"]["token"]')"
managed="$(curl -fsS -b "$JAR" -c "$JAR" -H "X-CSRF-Token: $TOKEN" --data-urlencode "name=e2e-relay" \
    --data-urlencode "url=${RELAY_BASE}/" --data-urlencode "token=$token" "$BASE/panel/api/tunnels/relays/add")"
must_succeed "$managed" "adding the relay"
RELAY_ID="$(field "$managed" 'r["obj"]["id"]')"
for key in $(field "$report" '" ".join(x["key"] for x in r["obj"]["last"]["results"] if x["state"] == "ok")'); do
    port=$NEXT_FORWARD NEXT_FORWARD=$((NEXT_FORWARD + 1))
    made="$(create api "$key" relay "$port" "$RELAY_ID")"
    [ "$(field "$made" 'r["success"]')" = "True" ] || relay_fail "creating $key on the managed relay: $made"
    id="$(field "$made" 'r["obj"]["tunnel"]["id"]')"
    CREATED=("$id")
    as_measured "$report" "$made" "$key" || relay_fail "the tunnel is not the one measured"
    for ((i = 0; i < 60; i++)); do
        both_ends_up "$id" && break
        sleep 1
    done
    both_ends_up "$id" || relay_fail "$key on the managed relay did not come up: $(api GET "/panel/api/tunnels/bench/created/$id")"
    wait_until 20 "$key on the managed relay to carry both" carries "$port" "$key"
    must_succeed "$(api POST "/panel/api/tunnels/del/$id")" "deleting $key"
    echo "  $key, by the managed relay: up on both servers and carrying"
done

log "tunnel test e2e passed"
