#!/usr/bin/env bash
# End-to-end check of browser inbounds: a real panel and the HTTPS proxy it
# runs, with curl in the browser's place in a network namespace of its own.
#
#   sudo deploy/test/browser-e2e.sh /path/to/manifold [/path/to/bin-folder]
#
# The optional bin folder holds the Xray binary and data files the panel runs;
# without it the check of routing rules is left out. Needs root, openssl, nft,
# iproute2, curl and python3. It uses port 21199/tcp besides what vpn-e2e-lib.sh uses.
set -euo pipefail

BIN="$(readlink -f "${1:?usage: browser-e2e.sh /path/to/manifold [/path/to/bin-folder]}")"
XRAY_DIR="${2:-}"
ENGINE_LOG_WORD=browser
# shellcheck source=deploy/test/vpn-e2e-lib.sh
source "$(dirname "$0")/vpn-e2e-lib.sh"
# The other engines' internet is the benchmark range (198.18.0.0/15), where this proxy goes nowhere.
INET_ADDR=203.0.113.2

PROXY_PORT=21199
SITE_PORT=8098
SITE_PID=""
SITE="http://${INET_ADDR}:${SITE_PORT}"
SECOND_ADDR=192.168.251.3

engine_cleanup() { [ -z "$SITE_PID" ] || kill "$SITE_PID" 2>/dev/null || true; }

password_of() { field "$(api GET "/panel/api/clients/get/$1")" 'r["obj"]["client"]["password"]'; }

# browse ACCOUNT PASSWORD URL [CURL OPTION...]: fetch a page as a browser with this login would.
browse() {
    local account="$1" password="$2" url="$3"
    shift 3
    ip netns exec "$CLIENT_NS" curl -sS --max-time 20 --noproxy '' --proxy "https://${HOST_ADDR}:${PROXY_PORT}" \
        --proxy-cacert "$WORK/cert.pem" --proxy-user "$account:$password" "$@" "$url"
}

# refusal ACCOUNT PASSWORD [CURL OPTION...]: the proxy's answer to a tunnel, such as 403.
refusal() {
    local account="$1" password="$2"
    shift 2
    browse "$account" "$password" "$SITE/small" --proxytunnel -o /dev/null -w '%{http_connect}' "$@" 2>/dev/null || true
}

is_refused_with() { [ "$(refusal "$2" "$3")" = "$1" ]; }

passes() { [ "$(browse "$1" "$2" "$SITE/small" --proxytunnel)" = "hello" ]; }

log "network"
network
ip netns exec "$CLIENT_NS" ip addr add "$SECOND_ADDR/24" dev mfe2ec1
log "a site on the internet"
mkdir -p "$WORK/site"
printf hello >"$WORK/site/small"
head -c 1000000 /dev/zero >"$WORK/site/large"
ip netns exec "$INET_NS" python3 -m http.server "$SITE_PORT" --bind "$INET_ADDR" --directory "$WORK/site" >/dev/null 2>&1 &
SITE_PID=$!
log "panel"
start_panel

log "inbound and accounts"
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -keyout "$WORK/key.pem" -out "$WORK/cert.pem" \
    -days 2 -subj "/CN=browser e2e" -addext "subjectAltName=IP:${HOST_ADDR}" 2>/dev/null
settings() { printf '{"server": {"domain": "%s", "certificateFile": "%s", "keyFile": "%s"}, "clients": []}' "$1" "$WORK/cert.pem" "$WORK/key.pem"; }
refused="$(api POST /panel/api/inbounds/add "$(python3 -c 'import json, sys; print(json.dumps({"remark": "e2e", "enable": True, "port": int(sys.argv[1]), "protocol": "browser", "settings": sys.argv[2]}))' "$PROXY_PORT" "$(settings de.example.com)")")"
[ "$(field "$refused" 'r["success"]')" = "False" ] || fail "an inbound was saved with a certificate that is not for its domain"
inbound_id="$(add_inbound browser "$PROXY_PORT" "$(settings "$HOST_ADDR")")"
add_client alice 0 "$inbound_id" 1
add_client bob 60000 "$inbound_id" 0
alice="$(password_of alice)"
bob="$(password_of bob)"
wait_until 30 "the proxy to let alice in" passes alice "$alice"

log "alice browses over HTTP/1.1 and HTTP/2, plain and in a tunnel, and is billed"
versions=(--compressed)
# curl speaks HTTP/2 to a proxy since 8.1; older systems leave that half to the panel's own tests.
if [[ "$(curl --help all)" == *--proxy-http2* ]]; then versions+=(--proxy-http2); fi
for version in "${versions[@]}"; do
    [ "$(browse alice "$alice" "$SITE/small" "$version")" = "hello" ] || fail "a plain page with $version"
    [ "$(browse alice "$alice" "$SITE/large" "$version" --proxytunnel | wc -c)" = 1000000 ] || fail "a tunnel with $version"
done
billed() { [ "$(field "$(api GET /panel/api/clients/traffic/alice)" "r['obj']['down'] >= 1000000 and r['obj']['up'] > 0")" = "True" ]; }
wait_until 40 "alice's traffic to be stored" billed

log "what alice uses right before the panel stops is billed"
sleep 12
read -r _ before <<<"$(used_by alice)"
browse alice "$alice" "$SITE/large" --proxytunnel -o /dev/null
restart_panel
read -r _ after <<<"$(used_by alice)"
used=$((after - before))
{ [ "$used" -ge 1000000 ] && [ "$used" -le 1010000 ]; } || fail "alice took 1000000 bytes before the restart and was billed $used"
wait_until 30 "the proxy to be back" passes alice "$alice"

log "a stranger, a wrong password, and the server's own services"
[ "$(refusal alice wrong)" = 407 ] || fail "a wrong password: $(refusal alice wrong)"
# Neither a visitor without a login nor one who guesses at a name learns that this is a proxy.
stranger="$(ip netns exec "$CLIENT_NS" curl -s --max-time 20 --noproxy '' --proxy "https://${HOST_ADDR}:${PROXY_PORT}" --proxy-cacert "$WORK/cert.pem" --proxytunnel -o /dev/null -w '%{http_connect}' "$SITE/small" 2>/dev/null || true)"
[ "$stranger" = 405 ] || fail "a tunnel without a login: $stranger"
[ "$(refusal nobody wrong)" = 405 ] || fail "a tunnel for an unknown name: $(refusal nobody wrong)"
[ "$(ip netns exec "$CLIENT_NS" curl -s -o /dev/null -w '%{http_code}' --cacert "$WORK/cert.pem" "https://${HOST_ADDR}:${PROXY_PORT}/")" = 404 ] || fail "a visitor does not find an ordinary web server"
for inside in "http://127.0.0.1:${PANEL_PORT}/" "http://203.0.113.1:${PANEL_PORT}/" "http://${HOST_ADDR}:${PANEL_PORT}/" "http://localhost:${PANEL_PORT}/" "http://169.254.169.254/"; do
    answer="$(browse alice "$alice" "$inside" --proxytunnel -o /dev/null -w '%{http_connect}' 2>/dev/null || true)"
    [ "$answer" = 403 ] || fail "$inside through the proxy: $answer"
done

log "alice's speed limit holds her browser to it"
download_mbps() {
    local bytes_per_second
    bytes_per_second="$(browse alice "$alice" "http://${INET_ADDR}:${SPEED_PORT}/" --proxytunnel -o /dev/null --max-time 3 -w '%{speed_download}' 2>/dev/null || true)"
    python3 -c 'import sys; print(int(float(sys.argv[1] or 0) * 8 / 1e6))' "${bytes_per_second:-0}"
}
check_speed_limit alice

log "a second device on alice's account is refused, and let in once the first is gone"
browse alice "$alice" "http://${INET_ADDR}:${SPEED_PORT}/" --proxytunnel -o /dev/null --max-time 60 2>/dev/null &
first=$!
holds() { [ "$(field "$(api GET /panel/api/clients/limits/alice)" 'len(r["obj"]["connections"])')" = 1 ]; }
wait_until 15 "alice's seat to be taken" holds
[ "$(refusal alice "$alice" --interface "$SECOND_ADDR")" = 403 ] || fail "a second device: $(refusal alice "$alice" --interface "$SECOND_ADDR")"
pkill -P "$first" || true
wait "$first" 2>/dev/null || true
second_passes() { [ "$(browse alice "$alice" "$SITE/small" --proxytunnel --interface "$SECOND_ADDR")" = "hello" ]; }
wait_until 40 "the second device to be let in" second_passes

log "the extension's login takes a seat and passes no traffic; the last browser to take it has it"
# The names and the password are those of internal/browserproxy/login.go, for a device called e2e.
read -r device_name device_login <<<"$(python3 - "$bob" <<'PY'
import base64, hashlib, hmac, sys
b64 = lambda raw: base64.urlsafe_b64encode(raw).rstrip(b"=").decode()
tag = hashlib.sha256(b"browser-device|e2e").hexdigest()[:16]
print(b64(b"bob") + "." + tag, b64(hmac.new(sys.argv[1].encode(), b"browser-proxy|" + tag.encode(), hashlib.sha256).digest()))
PY
)"
# self METHOD PASSWORD: ask the proxy itself, as the extension does.
self() {
    ip netns exec "$CLIENT_NS" curl -s --max-time 20 --cacert "$WORK/cert.pem" -X "$1" -u "$device_name:$2" "https://${HOST_ADDR}:${PROXY_PORT}/.well-known/browser-proxy"
}
[ "$(refusal "$device_name" "$device_login")" = 407 ] || fail "the device login passed traffic: $(refusal "$device_name" "$device_login")"
taken="$(self POST "$device_login")"
first_secret="$(field "$taken" 'r["secret"]')"
knock="$(field "$taken" 'r["knock"]')"
passes "$device_name" "$first_secret" || fail "the secret of the seat does not pass"
[ "$(browse "$device_name" "$first_secret" "http://$knock/" -o /dev/null -w '%{http_code}')" = 204 ] || fail "the knock with its login"
asked="$(ip netns exec "$CLIENT_NS" curl -s --max-time 20 --noproxy '' --proxy "https://${HOST_ADDR}:${PROXY_PORT}" --proxy-cacert "$WORK/cert.pem" -o /dev/null -w '%{http_code}' "http://$knock/" 2>/dev/null || true)"
[ "$asked" = 407 ] || fail "the knock without a login: $asked"
second_secret="$(field "$(self POST "$device_login")" 'r["secret"]')"
passes "$device_name" "$second_secret" || fail "the newer browser does not pass"
[ "$(refusal "$device_name" "$first_secret")" = 407 ] || fail "the older browser still passes: $(refusal "$device_name" "$first_secret")"
[ "$(field "$(self POST "$first_secret")" 'r["error"]')" = replaced ] || fail "the older browser is not told that it was replaced"
[ "$(field "$(self DELETE "$second_secret")" 'r["ok"]')" = True ] || fail "leaving"
[ "$(refusal "$device_name" "$second_secret")" = 407 ] || fail "the login of a browser that left still passes"

log "an extension before 2.3 passes with its login where its seat is, until the setting says no more"
read -r old_name old_login <<<"$(python3 - "$bob" <<'PY'
import base64, hashlib, hmac, sys
b64 = lambda raw: base64.urlsafe_b64encode(raw).rstrip(b"=").decode()
tag = hashlib.sha256(b"browser-device|old").hexdigest()[:16]
print(b64(b"bob") + "." + tag, b64(hmac.new(sys.argv[1].encode(), b"browser-proxy|" + tag.encode(), hashlib.sha256).digest()))
PY
)"
old_self() {
    ip netns exec "$CLIENT_NS" curl -s --max-time 20 --cacert "$WORK/cert.pem" -X "$1" -u "$old_name:$old_login" "https://${HOST_ADDR}:${PROXY_PORT}/.well-known/browser-proxy"
}
# without_login: Chrome's first request, which offers the login only once a 407 asks for it.
without_login() {
    ip netns exec "$CLIENT_NS" curl -s --max-time 20 --noproxy '' --proxy "https://${HOST_ADDR}:${PROXY_PORT}" --proxy-cacert "$WORK/cert.pem" \
        --proxytunnel -o /dev/null -w '%{http_connect}' "$SITE/small" 2>/dev/null || true
}
old_extensions() {
    local settings
    settings="$(python3 -c 'import json, sys; s = json.loads(sys.argv[1])["obj"]; s["appBrowserOldExtensions"] = sys.argv[2] == "true"; print(json.dumps(s))' \
        "$(api POST /panel/api/setting/all)" "$1")"
    must_succeed "$(api POST /panel/api/setting/update "$settings")" "setting appBrowserOldExtensions to $1"
}
[ "$(field "$(old_self POST)" 'r["ok"]')" = True ] || fail "an old extension taking its seat"
[ "$(without_login)" = 407 ] || fail "a request without a login from the old extension's place: $(without_login)"
passes "$old_name" "$old_login" || fail "the old extension's login where its seat is: $(refusal "$old_name" "$old_login")"
old_extensions false
wait_until 40 "the old extension's login to pass no more" is_refused_with 407 "$old_name" "$old_login"
[ "$(without_login)" = 405 ] || fail "with old extensions refused, a request without a login: $(without_login)"
old_extensions true
[ "$(field "$(old_self DELETE)" 'r["ok"]')" = True ] || fail "the old extension leaving"

if [ -n "$XRAY_DIR" ] || [ -n "${PANEL_URL:-}" ]; then
    log "a routing rule on the inbound sends browsers through Xray"
    tag="$(field "$(api GET "/panel/api/inbounds/get/$inbound_id")" 'r["obj"]["tag"]')"
    template() {
        field "$(curl -fsS -b "$JAR" -c "$JAR" -X POST -H "X-CSRF-Token: $TOKEN" "$BASE/panel/api/xray/")" 'json.dumps(json.loads(r["obj"])["xraySetting"]) if isinstance(r["obj"], str) else json.dumps(r["obj"]["xraySetting"])'
    }
    save_template() {
        must_succeed "$(curl -fsS -b "$JAR" -c "$JAR" -X POST -H "X-CSRF-Token: $TOKEN" --data-urlencode "xraySetting=$1" "$BASE/panel/api/xray/update")" "saving the routing"
    }
    original="$(template)"
    save_template "$(python3 - "$original" "$tag" <<'PY'
import json, sys
template = json.loads(sys.argv[1])
if isinstance(template, str):
    template = json.loads(template)
template["routing"]["rules"].insert(0, {"type": "field", "inboundTag": [sys.argv[2]], "outboundTag": "blocked"})
print(json.dumps(template))
PY
)"
    is_shut() { ! passes alice "$alice"; }
    wait_until 40 "Xray to take the browsers' traffic" is_shut
    save_template "$original"
    wait_until 40 "the browsers to go out directly again" passes alice "$alice"
fi

log "an account without a user limit is held to its IP limit on browsers"
# Addresses the proxy counts, as it counts none of a private network.
ip addr add 198.51.100.1/24 dev mfe2ec0
for address in 198.51.100.2 198.51.100.3; do ip netns exec "$CLIENT_NS" ip addr add "$address/24" dev mfe2ec1; done
ACCOUNTS+=(carol)
must_succeed "$(api POST /panel/api/clients/add "$(python3 -c 'import json, sys; print(json.dumps({"client": {"email": "carol", "enable": True, "limitIp": 1, "speedLimit": 8}, "inboundIds": [int(sys.argv[1])]}))' "$inbound_id")")" "adding carol"
carol="$(password_of carol)"
carol_passes_at() { [ "$(browse carol "$carol" "$SITE/small" --proxytunnel --interface "$1")" = "hello" ]; }
wait_until 30 "the proxy to let carol in" carol_passes_at 198.51.100.2
browse carol "$carol" "http://${INET_ADDR}:${SPEED_PORT}/" --proxytunnel -o /dev/null --max-time 60 --interface 198.51.100.2 2>/dev/null &
first=$!
carol_connected() { [ "$(field "$(api GET /panel/api/clients/limits/carol)" 'len(r["obj"]["connections"])')" -ge 1 ]; }
wait_until 15 "carol's browser to be connected" carol_connected
carol_passes_at 198.51.100.2 || fail "carol's second browser at the same address"
[ "$(refusal carol "$carol" --interface 198.51.100.3)" = 403 ] || fail "carol at a second address: $(refusal carol "$carol" --interface 198.51.100.3)"
[ "$(field "$(api GET /panel/api/clients/limits/carol)" 'r["obj"]["refusals"][0]["reason"]')" = ipLimit ] || fail "carol's refusal: $(api GET /panel/api/clients/limits/carol)"
pkill -P "$first" || true
wait "$first" 2>/dev/null || true
wait_until 40 "carol's second address to be let in once the first is gone" carol_passes_at 198.51.100.3
browse carol "$carol" "http://${INET_ADDR}:${SPEED_PORT}/" --proxytunnel -o /dev/null --max-time 60 --interface 198.51.100.3 2>/dev/null &
first=$!
wait_until 15 "carol's browser to be connected there" carol_connected
# Changed and deleted in bulk, an account's browsers follow before the panel answers.
must_succeed "$(api POST /panel/api/clients/bulkAdjust '{"emails":["carol"],"limitIp":2}')" "raising carol's IP limit"
carol_passes_at 198.51.100.2 || fail "carol at a second address once her IP limit is 2"
pkill -P "$first" || true
wait "$first" 2>/dev/null || true
must_succeed "$(api POST /panel/api/clients/bulkDel '{"emails":["carol"]}')" "deleting carol"
gone="$(ip netns exec "$CLIENT_NS" curl -s --cacert "$WORK/cert.pem" -u "carol:$carol" "https://${HOST_ADDR}:${PROXY_PORT}/.well-known/browser-proxy")"
[ "$(field "$gone" 'r["error"]')" = login ] || fail "carol, deleted, is told: $gone"

log "disabling alice shuts her out at once, and tells her browser why"
must_succeed "$(api POST /panel/api/clients/bulkDisable '{"emails":["alice"]}')" "disabling alice"
why="$(ip netns exec "$CLIENT_NS" curl -s --cacert "$WORK/cert.pem" -u "alice:$alice" "https://${HOST_ADDR}:${PROXY_PORT}/.well-known/browser-proxy")"
[ "$(field "$why" 'r["error"]')" = disabled ] || fail "alice is told: $why"
is_refused_with 403 alice "$alice" || fail "alice's traffic: $(refusal alice "$alice")"

log "bob runs out of quota and is cut off"
browse bob "$bob" "$SITE/large" --proxytunnel -o /dev/null || true
wait_until 60 "bob's account to be switched off" account_switched_off bob
wait_until 40 "bob to be refused" is_refused_with 403 bob "$bob"

log "all good"
