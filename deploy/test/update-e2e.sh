#!/usr/bin/env bash
# What an update does to customers nobody warned: accounts are made and connected on the version
# before, the panel is replaced, and the same clients with the same files have to go on.
#
#   sudo deploy/test/update-e2e.sh /path/to/old-manifold /path/to/new-manifold [/path/to/bin-folder]
#   sudo env PANEL_URL=... PANEL_USER=... PANEL_PASSWORD=... UPDATE_COMMAND=... \
#       deploy/test/update-e2e.sh - - /path/to/bin-folder
#
# The second form starts from an installed older service and runs UPDATE_COMMAND to replace it.
# The bin folder holds the Xray core and its data files. Needs root, openvpn, wireguard-tools, nft,
# iproute2, curl and python3. It uses ports 21294/udp, 21295/tcp, 21296/udp besides the shared ones.
set -euo pipefail

BIN="$1" NEW_BIN="$2"
XRAY_DIR="$(readlink -f "${3:?usage: update-e2e.sh OLD NEW BIN_FOLDER}")"
CORE="${XRAY_DIR}/xray-linux-$(dpkg --print-architecture 2>/dev/null || echo amd64)"
# shellcheck source=deploy/test/vpn-e2e-lib.sh
source "$(dirname "$0")/vpn-e2e-lib.sh"

OVPN_PORT=21294 VLESS_PORT=21295 WG_PORT=21296
WG_CONF=/etc/wireguard/mfe2eupd.conf
WEB_ADDR=45.45.45.2

engine_cleanup() {
    pkill -f "openvpn --config $WORK/" 2>/dev/null || true
    pkill -f "$WORK/vless.json" 2>/dev/null || true
    ip netns exec "$CLIENT_NS" wg-quick down "$WG_CONF" >/dev/null 2>&1 || true
    rm -f "$WG_CONF"
}

# add_customer EMAIL IDS: an account on several inbounds, for one device at a time.
add_customer() {
    ACCOUNTS+=("$1")
    must_succeed "$(api POST /panel/api/clients/add \
        "{\"client\": {\"email\": \"$1\", \"enable\": true, \"userLimit\": ${3:-0}}, \"inboundIds\": [$2]}")" "adding client $1"
}

# Each reaches the "internet" through its own tunnel, whose address its traffic leaves from.
over_openvpn() { ip netns exec "$CLIENT_NS" ping -c 2 -i 0.2 -W 2 -I tun0 "$INET_ADDR"; }
over_wireguard() { ip netns exec "$CLIENT_NS" ping -c 2 -i 0.2 -W 2 -I mfe2eupd "$INET_ADDR"; }
over_vless() {
    [ "$(ip netns exec "$CLIENT_NS" curl -s --max-time 5 -x socks5h://127.0.0.1:21080 "http://${WEB_ADDR}:${SPEED_PORT}/" |
        head -c 200000 | wc -c)" -eq 200000 ]
}

# used EMAIL: bytes in both directions.
used() { field "$(api GET "/panel/api/clients/traffic/$1")" "r['obj']['up'] + r['obj']['down']"; }

# Usage is stored every ten seconds, once each engine has reported it.
used_at_least() { [ "$(used "$1")" -ge "$2" ]; }

sub_id() { field "$(api GET "/panel/api/clients/get/$1")" 'r["obj"]["client"]["subId"]'; }

# handed_out EMAIL: every link and file an admin has given this customer. From 0.28.0 on a new
# OpenVPN file also has the device name itself; one from before goes on without.
handed_out() {
    python3 - "$(api GET "/panel/api/clients/subLinks/$(sub_id "$1")")" <<'PYTHON'
import base64, json, sys
for link in sorted(json.loads(sys.argv[1])["obj"]):
    if link.startswith("openvpn://"):
        payload = link[len("openvpn://"):]
        link = base64.urlsafe_b64decode(payload + "=" * (-len(payload) % 4)).decode().replace("push-peer-info\n", "")
    print(link)
PYTHON
}

# app_reads EMAIL: what a V2Ray app gets from the subscription link, without the names: only the
# first entry has the customer's, and WireGuard stood there before 0.28.0.
app_reads() { curl -fsS -A "v2rayNG/1.10.5" "http://${HOST_ADDR}:${SUB_AT}$(sub_id "$1")" | base64 -d | sed 's/#.*//' | grep -v '^$' | sort; }

log "the version before"
network
# The panel's routing keeps users from private ranges, which the shared "internet" address is in.
ip addr add 45.45.45.1/24 dev mfe2ei0
ip netns exec "$INET_NS" ip addr add "${WEB_ADDR}/24" dev mfe2ei1
INET_ADDR="$WEB_ADDR" start_speed_source
if [ -z "${PANEL_URL:-}" ]; then
    BIN="$(readlink -f "$BIN")" NEW_BIN="$(readlink -f "$NEW_BIN")"
fi
start_panel
SUB_AT="$(field "$(api POST /panel/api/setting/all)" '"%s%s" % (r["obj"]["subPort"], r["obj"]["subPath"])')"

ovpn="$(add_inbound openvpn "$OVPN_PORT" '{"server": {"proto": "udp", "subnet": "10.197.0.0/24", "dns": ["1.1.1.1"]}, "clients": []}')"
wg="$(add_inbound wireguard "$WG_PORT" "{\"secretKey\": \"$(wg genkey)\", \"clients\": []}")"
vless="$(add_inbound vless "$VLESS_PORT" '{"clients": [], "decryption": "none"}')"
add_customer single "$ovpn" 1
add_customer mobile "$wg" 1
add_customer apps "$vless,$wg,$ovpn"

client_link single openvpn:// | python3 -c '
import base64, sys
payload = sys.stdin.read().strip()[len("openvpn://"):]
sys.stdout.write(base64.urlsafe_b64decode(payload + "=" * (-len(payload) % 4)).decode())' >"$WORK/single.ovpn"
# Before 2.6 OpenVPN does not read a login out of the profile: its user types it in.
python3 - "$WORK/single.ovpn" "$WORK/single.auth" "$(openvpn --version | sed -n '1s/^OpenVPN \([0-9]*\.[0-9]*\).*/\1/p')" <<'PY'
import re, sys
profile = open(sys.argv[1]).read()
if tuple(map(int, sys.argv[3].split("."))) < (2, 6):
    block = re.search(r"<auth-user-pass>\n(.*?)\n</auth-user-pass>\n", profile, re.S)
    open(sys.argv[2], "w").write(block.group(1) + "\n")
    profile = profile.replace(block.group(0), "auth-user-pass %s\n" % sys.argv[2])
# Three tunnels share this client: each keeps to its own route.
open(sys.argv[1], "w").write(profile + "\nroute-nopull\nroute 198.18.0.0 255.255.255.128\ndev tun0\ndev-type tun\n")
PY
sed -i '0,/^dev tun$/{/^dev tun$/d}' "$WORK/single.ovpn"
wait_until 30 "the OpenVPN server to listen" sh -c "ss -lun | grep -q ':${OVPN_PORT} '"
ip netns exec "$CLIENT_NS" openvpn --config "$WORK/single.ovpn" >"$WORK/single.log" 2>&1 &

python3 - "$(client_link mobile wireguard://)" >"$WG_CONF" <<'PY'
import sys, urllib.parse
u = urllib.parse.urlsplit(sys.argv[1])
q = dict(urllib.parse.parse_qsl(u.query))
print("[Interface]\nPrivateKey = %s\nAddress = %s\nTable = off" % (urllib.parse.unquote(u.username), q["address"]))
print("[Peer]\nPublicKey = %s\nEndpoint = %s:%d\nAllowedIPs = 198.18.0.0/24\nPersistentKeepalive = 5" % (q["publickey"], u.hostname, u.port))
PY
chmod 600 "$WG_CONF"
ip netns exec "$CLIENT_NS" wg-quick up "$WG_CONF" >"$WORK/mobile.log" 2>&1 || fail "the WireGuard client: $(tail -n 3 "$WORK/mobile.log")"
ip netns exec "$CLIENT_NS" ip route add 198.18.0.128/25 dev mfe2eupd

python3 - "$(client_link apps vless://)" >"$WORK/vless.json" <<'PY'
import json, sys, urllib.parse
u = urllib.parse.urlsplit(sys.argv[1])
print(json.dumps({
    "inbounds": [{"listen": "127.0.0.1", "port": 21080, "protocol": "socks", "settings": {}}],
    "outbounds": [{"protocol": "vless", "settings": {"vnext": [{"address": u.hostname, "port": u.port,
        "users": [{"id": u.username, "encryption": "none"}]}]}}],
}))
PY
ip netns exec "$CLIENT_NS" "$CORE" run -c "$WORK/vless.json" >"$WORK/vless.log" 2>&1 &

for way in over_openvpn over_wireguard over_vless; do
    wait_until 60 "$way on the version before" "$way"
done
# The version before takes the first count of a new user as its starting point: some more is used.
apps_billed() { over_vless && used_at_least apps 200; }
wait_until 40 "apps's usage to be stored" apps_billed
for who in single mobile; do wait_until 40 "$who's usage to be stored" used_at_least "$who" 200; done
sleep 12
for who in single mobile apps; do
    handed_out "$who" >"$WORK/$who.links"
    used "$who" >"$WORK/$who.used"
done
app_reads apps | grep -v '^wireguard://\|^openvpn://' >"$WORK/apps.sub"
grep -q '^vless://' "$WORK/apps.sub" || fail "the app reads no VLESS from the version before"
settings="$(field "$(api POST /panel/api/setting/all)" 'json.dumps(r["obj"], sort_keys=True)')"

log "the update"
began=$(date +%s%N)
if [ -n "${PANEL_URL:-}" ]; then
    bash -c "$UPDATE_COMMAND" || fail "the update command"
    sign_in
else
    BIN="$NEW_BIN"
    restart_panel
fi
for way in over_openvpn over_wireguard over_vless; do
    wait_until 90 "$way after the update, with the client as it was" "$way"
    echo "   $way again after $((($(date +%s%N) - began) / 1000000)) ms"
done

log "what customers hold, and what they had used"
for who in single mobile apps; do
    diff <(handed_out "$who") "$WORK/$who.links" >&2 || fail "the links of $who changed with the update"
    used_at_least "$who" "$(cat "$WORK/$who.used")" || fail "$who had used $(cat "$WORK/$who.used") bytes and now $(used "$who")"
done
diff <(app_reads apps) "$WORK/apps.sub" >&2 || fail "a V2Ray app reads other proxies after the update, or more than proxies"
python3 - "$settings" "$(api POST /panel/api/setting/all)" <<'PY' || fail "the update changed settings"
import json, sys
before, after = json.loads(sys.argv[1]), json.loads(sys.argv[2])["obj"]
changed = {k: (v, after.get(k)) for k, v in before.items() if after.get(k) != v}
if changed:
    sys.exit("changed: %r" % changed)
PY

log "usage goes on being counted"
for who in single mobile; do
    before="$(used "$who")"
    if [ "$who" = single ]; then over_openvpn >/dev/null; else over_wireguard >/dev/null; fi
    wait_until 40 "$who's usage to grow" used_at_least "$who" $((before + 200))
done
if [ -z "${PANEL_URL:-}" ] && grep -E "ERROR|panic" "$WORK/panel.log" | grep -v "Xray exited\|failed to fetch" >&2; then
    echo "   (errors above are from the panel's log)"
fi
echo "PASS: an update leaves every customer connected, with the same files and the same usage"
