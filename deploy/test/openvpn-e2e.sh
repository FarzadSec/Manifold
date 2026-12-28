#!/usr/bin/env bash
# End-to-end check of OpenVPN inbounds: a real panel, the openvpn server it
# starts, and real clients in a network namespace of their own.
#
#   sudo deploy/test/openvpn-e2e.sh /path/to/manifold [/path/to/bin-folder]
#
# The optional bin folder holds the Xray binary and data files the panel runs;
# without it the panel runs without Xray. Needs root, openvpn, nft, iproute2,
# curl and python3. It uses ports 21194/udp and 21195/tcp besides what vpn-e2e-lib.sh uses.
set -euo pipefail

BIN="$(readlink -f "${1:?usage: openvpn-e2e.sh /path/to/manifold [/path/to/bin-folder]}")"
XRAY_DIR="${2:-}"
ENGINE_LOG_WORD=openvpn
# shellcheck source=deploy/test/vpn-e2e-lib.sh
source "$(dirname "$0")/vpn-e2e-lib.sh"

VPN_PORT=21194
TCP_PORT=21195

engine_cleanup() { pkill -f "openvpn --config $WORK/" 2>/dev/null || true; }

# connect NAME [PORT]: start an OpenVPN client for the account in the client namespace.
connect() {
    local link port="${2:-$VPN_PORT}"
    link="$(client_link "$1" openvpn://)"
    python3 - "$link" >"$WORK/$1.ovpn" <<'PY'
import base64, sys
payload = sys.argv[1][len("openvpn://"):]
sys.stdout.write(base64.urlsafe_b64decode(payload + "=" * (-len(payload) % 4)).decode())
PY
    grep -q "^remote ${HOST_ADDR} ${port}\$" "$WORK/$1.ovpn" || fail "profile of $1 has the wrong remote: $(grep '^remote' "$WORK/$1.ovpn")"
    if client_before_2_6; then
        login_from_file "$WORK/$1.ovpn" "$WORK/$1.auth"
    fi
    ip netns exec "$CLIENT_NS" openvpn --config "$WORK/$1.ovpn" >"$WORK/$1.log" 2>&1 &
}

# OpenVPN before 2.6, as on Ubuntu 22.04, does not read a login embedded in the
# profile. Such a client is given it in a file, where its user would type it in.
client_before_2_6() {
    local version major minor
    version="$(openvpn --version | sed -n '1s/^OpenVPN \([0-9]*\)\.\([0-9]*\).*/\1 \2/p')"
    read -r major minor <<<"$version"
    [ "$major" -lt 2 ] || { [ "$major" -eq 2 ] && [ "$minor" -lt 6 ]; }
}

login_from_file() {
    python3 - "$1" "$2" <<'PY'
import re, sys
profile = open(sys.argv[1]).read()
block = re.search(r"<auth-user-pass>\n(.*?)\n</auth-user-pass>\n", profile, re.S)
open(sys.argv[2], "w").write(block.group(1) + "\n")
open(sys.argv[1], "w").write(profile.replace(block.group(0), "auth-user-pass %s\n" % sys.argv[2]))
PY
}

# wait_connected NAME: like wait_until, with the client's own words when it does not connect.
wait_connected() {
    local i
    for ((i = 0; i < 40; i++)); do
        if grep -q "Initialization Sequence Completed" "$WORK/$1.log"; then
            return 0
        fi
        sleep 1
    done
    echo "--- $1: openvpn client" >&2
    tail -n 25 "$WORK/$1.log" >&2 || true
    fail "timed out after 40s waiting for $1 to connect"
}

client_gone() { ! pgrep -f "openvpn --config $WORK/$1.ovpn" >/dev/null; }

server_listening() { ss -lun | grep -q ":${VPN_PORT} "; }

server_gone() { ! server_listening; }

log "network"
network
log "panel"
start_panel

log "inbound and accounts"
inbound_id="$(add_inbound openvpn "$VPN_PORT" '{"server": {"proto": "udp", "subnet": "10.199.0.0/24", "dns": ["1.1.1.1"]}, "clients": []}')"
add_client alice 0 "$inbound_id" 1
# 60 kB of quota: the pings below use it up.
add_client bob 60000 "$inbound_id" 1
wait_until 30 "the OpenVPN server to listen" server_listening

log "alice connects, reaches the internet through the tunnel, and is billed"
connect alice
wait_connected alice
use_traffic 20 || fail "no answer through the tunnel and NAT"
wait_until 40 "alice's traffic to be stored" traffic_at_least alice 20000

log "alice reaches the server's private network with the admin's leave only"
check_private_network alice

log "alice's speed limit holds her tunnel to it"
check_speed_limit alice

log "what alice uses right before the panel stops is billed, and she is back after it"
billed_across_a_restart alice
wait_until 60 "alice to reach the internet again" reaches_internet

log "a second device on alice's account is refused"
# The two run on one machine, whose network card would name them the same device.
{ echo "setenv UV_DEVICE another"; cat "$WORK/alice.ovpn"; } >"$WORK/alice2.ovpn"
# openvpn exits with status 0 after an authentication failure, so only its log tells.
ip netns exec "$CLIENT_NS" timeout 30 openvpn --config "$WORK/alice2.ovpn" >"$WORK/alice2.log" 2>&1 || true
grep -q "AUTH_FAILED.*maximum number of devices" "$WORK/alice2.log" || fail "second device: $(tail -n 3 "$WORK/alice2.log")"

log "an admin sees who holds alice's seat and why the other was refused, and ends the session"
limits="$(api GET /panel/api/clients/limits/alice)"
[ "$(field "$limits" '[r["obj"]["users"], [x["reason"] for x in r["obj"]["refusals"]]]')" = "[1, ['userLimit']]" ] \
    || fail "alice's limits: $limits"
must_succeed "$(api POST /panel/api/clients/disconnect/alice "$(field "$limits" 'json.dumps({k: r["obj"]["connections"][0][k] for k in ("id", "node")})')")" "ending alice's session"
wait_until 20 "alice's client to be told to stop" client_gone alice
connect alice
wait_connected alice

log "disabling alice cuts her session"
must_succeed "$(api POST /panel/api/clients/bulkDisable '{"emails":["alice"]}')" "disabling alice"
wait_until 40 "alice's client to be refused" client_gone alice
grep -q "AUTH_FAILED.*switched off" "$WORK/alice.log" || fail "alice was not told that she is switched off: $(tail -n 3 "$WORK/alice.log")"

log "bob runs out of quota and is cut off"
connect bob
wait_connected bob
use_traffic 40 || fail "bob: no answer through the tunnel"
wait_until 60 "bob's account to be switched off" account_switched_off bob
wait_until 40 "bob's client to be refused" client_gone bob
grep -q "AUTH_FAILED.*used up its traffic" "$WORK/bob.log" || fail "bob was not told that his traffic is used up: $(tail -n 3 "$WORK/bob.log")"

log "carol connects over TCP and is billed"
tcp_inbound_id="$(add_inbound openvpn "$TCP_PORT" '{"server": {"proto": "tcp", "subnet": "10.196.0.0/24", "dns": ["1.1.1.1"]}, "clients": []}')"
add_client carol 0 "$tcp_inbound_id" 1
tcp_listening() { ss -ltn | grep -q ":${TCP_PORT} "; }
wait_until 30 "the OpenVPN server to listen on TCP" tcp_listening
connect carol "$TCP_PORT"
wait_connected carol
use_traffic 20 || fail "carol: no answer through the tunnel"
wait_until 40 "carol's traffic to be stored" traffic_at_least carol 20000
pkill -f "openvpn --config $WORK/carol.ovpn" || true
must_succeed "$(api POST "/panel/api/inbounds/del/$tcp_inbound_id")" "deleting the TCP inbound"

log "deleting the inbound stops its server"
must_succeed "$(api POST "/panel/api/inbounds/del/$inbound_id")" "deleting the inbound"
wait_until 20 "the server to stop listening" server_gone
if nft list table ip "manifold_ovpn${inbound_id}" >/dev/null 2>&1; then
    fail "the NAT table outlived the inbound"
fi
if ip link show "mfovpn${inbound_id}" >/dev/null 2>&1; then
    fail "the tunnel device outlived the inbound"
fi

echo "PASS"
