#!/usr/bin/env bash
# End-to-end check of BackPack 2's HTTPS tunnels: a panel gets the programs they run beside
# BackPack, uploaded as an admin does whose server cannot reach GitHub, and runs both ends of
# a native and an xhttp tunnel, each of which has to carry a file through a forwarded port.
#
#   sudo deploy/test/tunnel-https-e2e.sh /path/to/manifold /path/to/bin-folder
#
# With PANEL_URL it does so on the installed service, inside its sandbox, which is what this
# is for: sing-box, Xray and Chromium's network code are started by it nowhere else.
# HELPER_ARCHIVES may name a folder that already holds the archives. Needs root, curl, python3.
set -euo pipefail

BIN="$(readlink -f "${1:?usage: tunnel-https-e2e.sh /path/to/manifold /path/to/bin-folder}")"
XRAY_DIR="$(readlink -f "${2:?usage: tunnel-https-e2e.sh /path/to/manifold /path/to/bin-folder}")"
ENGINE_LOG_WORD=backpack
# shellcheck source=deploy/test/vpn-e2e-lib.sh
source "$(dirname "$0")/vpn-e2e-lib.sh"

FILES_PORT=18480
FILES_PID=""
TUNNELS=()

engine_cleanup() {
    local id
    for id in "${TUNNELS[@]}"; do
        api POST "/panel/api/tunnels/del/$id" >/dev/null 2>&1 || true
    done
    [ -z "$FILES_PID" ] || kill "$FILES_PID" 2>/dev/null || true
}

# add_end NAME TRANSPORT ROLE PORT FORWARD: one end of a tunnel over this server's loopback.
add_end() {
    local answer id
    answer="$(api POST /panel/api/tunnels/add "$(python3 - "$@" "$FILES_PORT" <<'PY'
import json, sys
name, transport, role, port, forward, target = sys.argv[1:]
settings = {"engine": 2, "transport": transport, "port": int(port), "token": "5e" * 24, "publicAddr": "127.0.0.1",
            "forwards": [{"listen": forward, "target": target, "proto": "tcp"}]}
settings["remoteAddr" if role == "client" else "sni"] = "127.0.0.1" if role == "client" or transport == "native" else ""
print(json.dumps({"name": name, "kind": "reverse", "role": role, "enable": True, "relayId": 0, "settings": settings}))
PY
)")"
    must_succeed "$answer" "adding the $3 end of $2"
    id="$(field "$answer" 'r["obj"]["id"]')"
    TUNNELS+=("$id")
}

carries() { curl -fsS -m 20 -o "$WORK/got" "http://127.0.0.1:$1/file" && cmp -s "$WORK/files/file" "$WORK/got"; }

helper_there() {
    [ "$(field "$(api GET /panel/api/tunnels/engines)" "all(h['installed'] for h in r['obj']['helpers'])")" = "True" ]
}

# The installed panel is reached at the address this gives the host.
log "network"
network
log "panel"
start_panel

log "a file that is not the pinned release is refused"
echo "not an archive" >"$WORK/wrong"
refused="$(curl -fsS -b "$JAR" -c "$JAR" -H "X-CSRF-Token: $TOKEN" -F tool=xray -F "archive=@$WORK/wrong" \
    "$BASE/panel/api/tunnels/helpers/install")"
[ "$(field "$refused" 'r["success"]')" = "False" ] || fail "an unknown file was installed as Xray: $refused"

log "the programs of the HTTPS tunnels are uploaded"
engines="$(api GET /panel/api/tunnels/engines)"
for tool in sing-box naive xray; do
    url="$(field "$engines" "next(h['url'] for h in r['obj']['helpers'] if h['tool'] == '$tool')")"
    archive="${HELPER_ARCHIVES:-$WORK}/${url##*/}"
    [ -f "$archive" ] || curl -fsSL --retry 3 -o "$archive" "$url"
    must_succeed "$(curl -fsS -b "$JAR" -c "$JAR" -H "X-CSRF-Token: $TOKEN" -F "tool=$tool" -F "archive=@$archive" \
        "$BASE/panel/api/tunnels/helpers/install")" "installing $tool"
done
helper_there || fail "a program is not there after it was installed"

mkdir -p "$WORK/files"
head -c 4000000 /dev/urandom >"$WORK/files/file"
python3 -m http.server "$FILES_PORT" --bind 127.0.0.1 --directory "$WORK/files" >/dev/null 2>&1 &
FILES_PID=$!

port=18481
for transport in native xhttp; do
    log "$transport, both ends on this panel"
    add_end "e2e-$transport-relay" "$transport" server "$port" "$((port + 1))"
    add_end "e2e-$transport-panel" "$transport" client "$port" "$((port + 1))"
    wait_until 90 "a file through the $transport tunnel" carries "$((port + 1))"
    port=$((port + 2))
done

log "HTTPS tunnels e2e passed"
