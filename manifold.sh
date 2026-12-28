#!/usr/bin/env bash
# Manages a Manifold install. Installed as /usr/bin/manifold; with no command it
# opens a menu, so the panel can be repaired while its web pages are down.
set -euo pipefail

REPO="${MANIFOLD_REPO:-FarzadSec/Manifold}"
INSTALL_DIR=/usr/local/manifold
BIN="${INSTALL_DIR}/manifold"
DATA_DIR=/etc/manifold
ENV_FILE=/etc/default/manifold
LOG_DIR="${MANIFOLD_LOG_FOLDER:-/var/log/manifold}"
GEO_DIR="${INSTALL_DIR}/bin"
SYSCTL_DIR=/etc/sysctl.d
MODULES_DIR=/etc/modules-load.d
MEMINFO=/proc/meminfo
JAIL=manifold-ipl
MENU_DONE=100
DB_FILE="${DATA_DIR}/manifold.db"
# A new local PostgreSQL server is this major from the PostgreSQL project's own repository.
PG_MAJOR=18
PG_NAME=manifold
UNIT_DROPIN=/etc/systemd/system/manifold.service.d/postgresql.conf

if [ -t 1 ]; then
    red=$'\033[0;31m' green=$'\033[0;32m' yellow=$'\033[0;33m' plain=$'\033[0m'
else
    red="" green="" yellow="" plain=""
fi

IP4_SOURCES=(https://api4.ipify.org https://ipv4.icanhazip.com https://v4.api.ipinfo.io/ip
    https://ipv4.myexternalip.com/raw https://4.ident.me https://check-host.net/ip)
IP6_SOURCES=(https://api6.ipify.org https://ipv6.icanhazip.com https://6.ident.me)

usage() {
    cat <<'USAGE'
Usage: manifold [command]

With no command, manifold opens a menu with everything below.

Service
  start | stop | restart     Control the panel service
  restart-xray               Restart Xray only
  status                     Show the service state
  enable | disable           Start the panel at boot, or not
  log [N]                    Show the last N log lines (default 100)
  log -f                     Follow the log
  doctor                     Look for what keeps the panel from being reached

Tunnels
  tunnel list                Every tunnel end here and how it is doing
  tunnel import CODE         Add the end a pairing code describes
  relay-token                A token your Manifold panel manages this relay's tunnels with

Panel
  settings                   Show the panel port, URL path, address and login state
  login [NAME PASSWORD]      Set the panel login; random when omitted
  port N                     Set the panel port
  path /p/                   Set the panel URL path
  cert ...                   Get or set the panel's certificate (see: manifold cert)
  backup ...                 Make, open or restore a full backup (see: manifold backup)
  setting ...                Pass options to the panel's own `setting` command
  migrate-db ...             Pass options to the panel's `migrate-db` command
  version                    Show the installed version

Database
  db                         Which database the panel runs on, and its state
  db postgres [DSN]          Move the panel onto PostgreSQL: a server installed here,
                             or the one DSN names (postgres://user:pass@host:5432/db)
  db sqlite                  Move the panel back onto SQLite
  db client [MAJOR]          Install the PostgreSQL client tools the panel's backups use

IP limit
  iplimit install            Install Fail2ban and the jail that enforces client IP limits
  iplimit remove             Remove the jail
  iplimit status             Show the jail state
  banlog                     Show the last bans

Server
  tune [on|off|status]       Set the kernel up for VPN traffic: larger socket buffers and
                             connection table, BBR. Raises values, never lowers one; off undoes it
  bbr enable|disable         Switch TCP congestion control to BBR, or back
  geo [main|IR|RU|all]       Update Xray's geo files (update-all-geofiles: all)

Maintenance
  update [installer options] Install the latest release, or --version vX.Y.Z
  uninstall [--purge]        Remove Manifold; --purge also deletes its data
USAGE
}

die() {
    echo "${red}error:${plain} $*" >&2
    exit 1
}

info() { echo "${green}$*${plain}"; }
warn() { echo "${yellow}$*${plain}"; }

need_root() {
    [ "$(id -u)" -eq 0 ] || die "run this command as root"
}

random_string() {
    LC_ALL=C tr -dc 'a-zA-Z0-9' </dev/urandom | head -c "$1" || true
}

# confirm QUESTION [y|n]: the answer, with the default for an empty one.
confirm() {
    local reply="" default="${2:-n}" hint="[y/N]"
    [ "$default" = y ] && hint="[Y/n]"
    read -rp "$1 $hint: " reply || true
    [ -n "$reply" ] || reply="$default"
    case "$reply" in y | Y | yes | YES) return 0 ;; *) return 1 ;; esac
}

valid_port() {
    [[ "$1" =~ ^[0-9]+$ ]] && [ "$1" -ge 1 ] && [ "$1" -le 65535 ]
}

valid_ipv4() {
    local IFS=. part
    [[ "$1" =~ ^[0-9]{1,3}(\.[0-9]{1,3}){3}$ ]] || return 1
    for part in $1; do
        [ "$part" -le 255 ] || return 1
    done
}

valid_ipv6() {
    [[ "$1" == *:* && "$1" =~ ^[0-9A-Fa-f:.]+$ ]]
}

valid_domain() {
    [[ "$1" =~ ^(\*\.)?([A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?\.)+[A-Za-z]{2,63}$ ]]
}

# public_ip: this server's address as the internet sees it, IPv4 before IPv6.
public_ip() {
    local url ip
    for url in "${IP4_SOURCES[@]}"; do
        ip=$(curl -fsS --max-time 3 "$url" 2>/dev/null | tr -d '[:space:]"') || continue
        if valid_ipv4 "$ip"; then
            echo "$ip"
            return 0
        fi
    done
    for url in "${IP6_SOURCES[@]}"; do
        ip=$(curl -fsS --max-time 3 "$url" 2>/dev/null | tr -d '[:space:]"') || continue
        if valid_ipv6 "$ip"; then
            echo "$ip"
            return 0
        fi
    done
    return 1
}

restart_if_running() {
    if systemctl is-active --quiet manifold 2>/dev/null; then
        systemctl restart manifold
        info "The panel was restarted."
    fi
}

# apply_setting OPTIONS: a new login's password comes in MANIFOLD_PANEL_PASSWORD, not on a
# command line, which every user of the server can read.
apply_setting() {
    need_root
    local out
    out=$("$BIN" setting "$@" 2>&1) || die "$out"
    case "$out" in
        *Failed*) die "$out" ;;
    esac
    restart_if_running
}

set_login() {
    local name="${1:-}" pass="${2:-}"
    [ -n "$name" ] || name=$(random_string 10)
    [ -n "$pass" ] || pass=$(random_string 16)
    MANIFOLD_PANEL_PASSWORD="$pass" apply_setting -username "$name"
    echo "Username: ${name}"
    echo "Password: ${pass}"
}

# setting_value KEY: one line of "manifold setting -show".
setting_value() {
    "$BIN" setting -show 2>/dev/null | awk -F': *' -v k="$1" '$1 == k && !seen++ { print $2 }'
}

# url_host HOST: the host as it goes in a URL, with an IPv6 address bracketed.
url_host() {
    case "$1" in *:*) echo "[$1]" ;; *) echo "$1" ;; esac
}

# cert_name FILE: the first name a certificate is for, DNS or IP.
cert_name() {
    command -v openssl >/dev/null 2>&1 || return 1
    openssl x509 -in "$1" -noout -ext subjectAltName 2>/dev/null |
        grep -oE '(DNS|IP Address):[^,[:space:]]+' | head -n 1 | cut -d: -f2- | sed 's/^\*\.//'
}

access_url() {
    local port path cert host scheme=http
    port=$(setting_value port)
    path=$(setting_value webBasePath)
    cert=$("$BIN" setting -getCert 2>/dev/null | sed -n 's/^cert: //p')
    if [ -n "$cert" ]; then
        scheme=https
        host=$(cert_name "$cert" || true)
    fi
    [ -n "${host:-}" ] || host=$(public_ip || echo SERVER-IP)
    echo "${scheme}://$(url_host "$host"):${port}${path}"
}

show_settings() {
    "$BIN" setting -show
    "$BIN" setting -getListen | grep -v '^listenIP: *$' || true
    "$BIN" setting -getCert | grep -E '^(cert|key): .' || true
    echo "Access URL: $(access_url)"
}

# The panel starts Xray by a path relative to its folder, so the executable is
# what names it, not the command line.
xray_running() {
    local exe
    for exe in /proc/[0-9]*/exe; do
        case "$(readlink "$exe" 2>/dev/null)" in
            "${INSTALL_DIR}/bin/xray-linux-"*) return 0 ;;
        esac
    done
    return 1
}

show_status() {
    local state edition=full
    if [ ! -x "$BIN" ]; then
        echo "Panel state: ${red}Not installed${plain}"
        return 0
    fi
    if systemctl is-active --quiet manifold 2>/dev/null; then
        state="${green}Running${plain}"
    else
        state="${yellow}Not running${plain}"
    fi
    echo "Panel state: ${state}"
    if systemctl is-enabled --quiet manifold 2>/dev/null; then
        echo "Start automatically: ${green}Yes${plain}"
    else
        echo "Start automatically: ${red}No${plain}"
    fi
    if [ -f "$ENV_FILE" ] && grep -q '^MANIFOLD_EDITION=tunnel$' "$ENV_FILE"; then
        edition=tunnel
    fi
    echo "Database: $(db_label)"
    if [ "$edition" = tunnel ]; then
        echo "Edition: ${green}Manifold Relay${plain} (tunnels only)"
    elif xray_running; then
        echo "Xray state: ${green}Running${plain}"
    else
        echo "Xray state: ${red}Not running${plain}"
    fi
}

restart_xray() {
    need_root
    systemctl reload manifold
    info "Xray is restarting; its state shows in a few seconds."
}

# --- menu actions on the panel's settings ---

reset_login() {
    local name="" pass="" args
    confirm "Reset the panel's username and password?" || return 0
    read -rp "New username [random]: " name || true
    read -rp "New password [random]: " pass || true
    [ -n "$name" ] || name=$(random_string 10)
    [ -n "$pass" ] || pass=$(random_string 16)
    args=(-username "$name")
    if confirm "Also turn off two-factor authentication?"; then
        args+=(-resetTwoFactor)
    fi
    MANIFOLD_PANEL_PASSWORD="$pass" apply_setting "${args[@]}"
    echo "Username: ${green}${name}${plain}"
    echo "Password: ${green}${pass}${plain}"
}

reset_path() {
    local path
    confirm "Give the panel a new random URL path?" || return 0
    path="/$(random_string 18)/"
    apply_setting -webBasePath "$path"
    echo "URL path: ${green}${path}${plain}"
}

reset_settings() {
    confirm "Reset every panel setting to its default? Inbounds, users and the login are kept" || return 0
    need_root
    "$BIN" setting -reset
    restart_if_running
}

change_port() {
    local port=""
    read -rp "New panel port [1-65535]: " port || true
    valid_port "$port" || die "not a port: ${port}"
    apply_setting -port "$port"
    echo "The panel answers on port ${green}${port}${plain}. Open it in the firewall if needed."
}

reset_two_factor() {
    confirm "Turn off two-factor authentication for the panel owner?" || return 0
    apply_setting -resetTwoFactor
}

new_api_token() {
    confirm "Make a new API token? A CLI token made before stops working" || return 0
    need_root
    "$BIN" setting -getApiToken
}

listen_everywhere() {
    apply_setting -listenIP 0.0.0.0
    info "The panel listens on every address again."
}

ssh_forwarding() {
    local listen port path ip choice=""
    listen=$("$BIN" setting -getListen | sed -n 's/^listenIP: //p')
    port=$(setting_value port)
    path=$(setting_value webBasePath)
    echo "  1. Listen on 127.0.0.1 only, and reach the panel through an SSH tunnel"
    echo "  2. Listen on every address again"
    echo "  0. Back"
    read -rp "Choose: " choice || true
    case "$choice" in
        1)
            apply_setting -listenIP 127.0.0.1
            listen=127.0.0.1
            ;;
        2) listen_everywhere; return 0 ;;
        *) return 0 ;;
    esac
    ip=$(public_ip || echo SERVER-IP)
    echo "From your computer:"
    echo "  ${yellow}ssh -L 2222:${listen}:${port} root@${ip}${plain}"
    echo "then open ${yellow}http://localhost:2222${path}${plain}"
}

# --- certificates ---

# issue_cert ARGS...: "manifold cert issue" with ARGS, then the panel serves it.
issue_cert() {
    need_root
    if "$BIN" cert issue "$@"; then
        restart_if_running
        echo "Panel address: ${green}$(access_url)${plain}"
        return 0
    fi
    warn "HTTP-01 needs port 80 free on this server and open to the internet."
    return 1
}

cert_for_domain() {
    local domain="" email=""
    read -rp "Domain that points at this server: " domain || true
    valid_domain "$domain" && [[ "$domain" != \** ]] || die "not a domain name: ${domain}"
    read -rp "Email for Let's Encrypt's notices [none]: " email || true
    if [ -n "$email" ]; then
        issue_cert -domain "$domain" -email "$email"
    else
        issue_cert -domain "$domain"
    fi
}

cert_for_ip() {
    local ip=""
    ip=$(public_ip || true)
    if [ -z "$ip" ] || ! confirm "Get a certificate for ${ip}?" y; then
        read -rp "This server's public IP address: " ip || true
    fi
    valid_ipv4 "$ip" || valid_ipv6 "$ip" || die "not an IP address: ${ip}"
    echo "Let's Encrypt gives an IP address a six-day certificate; the panel renews it on its own."
    issue_cert -domain "$ip"
}

cert_over_dns() {
    local provider="" choice="" names="" token=""
    echo "  1. Cloudflare"
    echo "  2. ArvanCloud"
    read -rp "DNS provider: " choice || true
    case "$choice" in
        1) provider=cloudflare ;;
        2) provider=arvancloud ;;
        *) die "choose 1 or 2" ;;
    esac
    read -rp "Domains, comma separated (*.example.com,example.com): " names || true
    [ -n "$names" ] || die "no domain given"
    read -rsp "The provider's API token: " token || true
    echo
    [ -n "$token" ] || die "no token given"
    MANIFOLD_DNS_TOKEN="$token" issue_cert -domain "$names" -dns "$provider"
}

cert_from_files() {
    local cert="" key=""
    read -rp "Certificate (full chain) file: " cert || true
    read -rp "Private key file: " key || true
    [ -r "$cert" ] || die "cannot read ${cert}"
    [ -r "$key" ] || die "cannot read ${key}"
    need_root
    "$BIN" cert -webCert "$cert" -webCertKey "$key"
    restart_if_running
}

cert_remove() {
    confirm "Stop serving a certificate, so the panel answers over plain HTTP?" || return 0
    need_root
    "$BIN" cert -reset
    restart_if_running
    echo "Panel address: $(access_url)"
}

cert_show() {
    local cert
    cert=$("$BIN" setting -getCert | sed -n 's/^cert: //p')
    if [ -z "$cert" ]; then
        warn "The panel serves no certificate: it answers over plain HTTP."
        return 0
    fi
    echo "cert: ${cert}"
    if command -v openssl >/dev/null 2>&1; then
        openssl x509 -in "$cert" -noout -subject -issuer -enddate -ext subjectAltName 2>/dev/null ||
            warn "The file cannot be read as a certificate."
    fi
}

cert_menu() {
    local choice=""
    echo "  1. Let's Encrypt certificate for a domain"
    echo "  2. Let's Encrypt certificate for this server's IP address"
    echo "  3. Let's Encrypt certificate through Cloudflare or ArvanCloud DNS (wildcards too)"
    echo "  4. Use certificate files I already have"
    echo "  5. Show the panel's certificate"
    echo "  6. Remove the panel's certificate (plain HTTP)"
    echo "  0. Back"
    read -rp "Choose: " choice || true
    case "$choice" in
        1) cert_for_domain ;;
        2) cert_for_ip ;;
        3) cert_over_dns ;;
        4) cert_from_files ;;
        5) cert_show ;;
        6) cert_remove ;;
    esac
}

# --- IP limit ---

# private_logs FILE...: the files are there, for root alone: their lines name customers and their addresses.
private_logs() {
    (umask 077 && touch "$@")
    chmod 600 "$@"
}

# Writes the Fail2ban jail that bans a client address the panel reported as over its IP limit.
# $1 = log folder, $2 = comma-separated ports that must never be blocked, $3 = ban minutes.
write_iplimit_jail() {
    local log_folder="$1" exempt_ports="$2" bantime="${3:-30}"
    mkdir -p "$log_folder" /etc/fail2ban/jail.d /etc/fail2ban/filter.d /etc/fail2ban/action.d
    private_logs "${log_folder}/ip-limit.log" "${log_folder}/ip-limit-banned.log"

    cat >"/etc/fail2ban/jail.d/${JAIL}.conf" <<JAILCONF
[${JAIL}]
enabled=true
backend=auto
filter=${JAIL}
action=${JAIL}
logpath=${log_folder}/ip-limit.log
maxretry=1
findtime=32
bantime=${bantime}m
JAILCONF

    cat >"/etc/fail2ban/filter.d/${JAIL}.conf" <<'FILTERCONF'
[Definition]
datepattern = ^%%Y/%%m/%%d %%H:%%M:%%S
failregex   = \[LIMIT_IP\]\s*Email\s*=\s*<F-USER>.+</F-USER>\s*\|\|\s*Disconnecting OLD IP\s*=\s*<ADDR>\s*\|\|\s*Timestamp\s*=\s*\d+
ignoreregex =
FILTERCONF

    cat >"/etc/fail2ban/action.d/${JAIL}.conf" <<ACTIONCONF
[INCLUDES]
before = iptables-allports.conf

[Definition]
actionstart = <iptables> -N f2b-<name>
              <iptables> -A f2b-<name> -j <returntype>
              <iptables> -I <chain> -j f2b-<name>

actionstop = <iptables> -D <chain> -j f2b-<name>
             <actionflush>
             <iptables> -X f2b-<name>

actioncheck = <iptables> -n -L <chain> | grep -q 'f2b-<name>[ \t]'

actionban = <iptables> -I f2b-<name> 1 -s <ip> -p tcp -m multiport ! --dports <exemptports> -j <blocktype>
            <iptables> -I f2b-<name> 1 -s <ip> -p udp -m multiport ! --dports <exemptports> -j <blocktype>
            echo "\$(date +"%%Y/%%m/%%d %%H:%%M:%%S")   BAN   [Email] = <F-USER> [IP] = <ip> banned for <bantime> seconds." >> ${log_folder}/ip-limit-banned.log

actionunban = <iptables> -D f2b-<name> -s <ip> -p tcp -m multiport ! --dports <exemptports> -j <blocktype>
              <iptables> -D f2b-<name> -s <ip> -p udp -m multiport ! --dports <exemptports> -j <blocktype>
              echo "\$(date +"%%Y/%%m/%%d %%H:%%M:%%S")   UNBAN   [Email] = <F-USER> [IP] = <ip> unbanned." >> ${log_folder}/ip-limit-banned.log

[Init]
name = default
chain = INPUT
exemptports = ${exempt_ports}
ACTIONCONF
}

# jail_bantime FILE: the ban minutes a written jail holds, 30 when there is none.
jail_bantime() {
    local minutes
    minutes=$(sed -n 's/^bantime=\([0-9]*\)m$/\1/p' "$1" 2>/dev/null || true)
    echo "${minutes:-30}"
}

ssh_ports() {
    local ports
    ports=$(grep -oE '^[[:space:]]*Port[[:space:]]+[0-9]+' /etc/ssh/sshd_config 2>/dev/null | grep -oE '[0-9]+' | paste -sd, - || true)
    echo "${ports:-22}"
}

# Ports a ban must never cover, so an over-limit client cannot lock the operator out.
exempt_ports() {
    local panel_port
    panel_port=$(setting_value port || true)
    if [ -n "$panel_port" ]; then
        echo "$(ssh_ports),${panel_port}"
    else
        ssh_ports
    fi
}

show_banlog() {
    local banned="${LOG_DIR}/ip-limit-banned.log"
    if [ -s "$banned" ]; then
        tail -n 20 "$banned"
    else
        echo "No bans yet."
    fi
}

iplimit() {
    case "${1:-}" in
        install)
            need_root
            if ! command -v fail2ban-client >/dev/null; then
                if command -v apt-get >/dev/null; then
                    apt-get update -qq && apt-get install -y -qq fail2ban
                elif command -v dnf >/dev/null; then
                    dnf install -y -q fail2ban
                else
                    die "install Fail2ban with your package manager, then run this again"
                fi
            fi
            write_iplimit_jail "$LOG_DIR" "$(exempt_ports)" "$(jail_bantime "/etc/fail2ban/jail.d/${JAIL}.conf")"
            systemctl enable --quiet fail2ban
            systemctl restart fail2ban
            echo "The IP limit jail is installed."
            ;;
        write-config)
            write_iplimit_jail "$LOG_DIR" "$(exempt_ports)" "$(jail_bantime "/etc/fail2ban/jail.d/${JAIL}.conf")"
            ;;
        bantime)
            need_root
            valid_port "${2:-}" || die "usage: manifold iplimit bantime MINUTES"
            write_iplimit_jail "$LOG_DIR" "$(exempt_ports)" "$2"
            systemctl restart fail2ban
            echo "Bans now last ${2} minutes."
            ;;
        unban-all)
            need_root
            fail2ban-client reload --restart --unban "$JAIL"
            : >"${LOG_DIR}/ip-limit-banned.log"
            echo "Every address is unbanned."
            ;;
        ban | unban)
            need_root
            valid_ipv4 "${2:-}" || valid_ipv6 "${2:-}" || die "usage: manifold iplimit ${1} IP"
            fail2ban-client set "$JAIL" "${1}ip" "$2"
            ;;
        remove)
            need_root
            rm -f "/etc/fail2ban/jail.d/${JAIL}.conf" "/etc/fail2ban/filter.d/${JAIL}.conf" "/etc/fail2ban/action.d/${JAIL}.conf"
            if systemctl is-active --quiet fail2ban 2>/dev/null; then
                systemctl restart fail2ban
            fi
            echo "The IP limit jail is removed."
            ;;
        status)
            fail2ban-client status "$JAIL"
            ;;
        log) show_banlog ;;
        *) die "usage: manifold iplimit install|remove|status|log|bantime MINUTES|unban-all|ban IP|unban IP" ;;
    esac
}

iplimit_menu() {
    local choice="" value=""
    echo "  1. Install Fail2ban and the IP limit jail"
    echo "  2. Change how long a ban lasts"
    echo "  3. Unban everyone"
    echo "  4. Ban log"
    echo "  5. Ban an IP address"
    echo "  6. Unban an IP address"
    echo "  7. Jail status"
    echo "  8. Remove the jail"
    echo "  0. Back"
    read -rp "Choose: " choice || true
    case "$choice" in
        1) iplimit install ;;
        2)
            read -rp "Ban length in minutes [30]: " value || true
            iplimit bantime "${value:-30}"
            ;;
        3) confirm "Unban every address?" && iplimit unban-all ;;
        4) show_banlog ;;
        5) read -rp "IP address to ban: " value || true; iplimit ban "$value" ;;
        6) read -rp "IP address to unban: " value || true; iplimit unban "$value" ;;
        7) iplimit status ;;
        8) confirm "Remove the IP limit jail?" && iplimit remove ;;
    esac
}

# --- firewall (ufw) ---

# port_list SPEC: SPEC is ports and ranges, as 80,443,2000-2100; each prints on its own line.
port_list() {
    local item first last
    [[ "$1" =~ ^[0-9]+(-[0-9]+)?(,[0-9]+(-[0-9]+)?)*$ ]] || return 1
    for item in ${1//,/ }; do
        first=${item%-*} last=${item#*-}
        valid_port "$first" && valid_port "$last" && [ "$first" -le "$last" ] || return 1
        echo "$item"
    done
}

# ufw_ports allow|delete SPEC: open or close the ports for TCP and UDP.
ufw_ports() {
    local verb="$1" ports item
    ports=$(port_list "$2") || die "not ports: ${2} (as 80,443,2000-2100)"
    for item in $ports; do
        if [ "$verb" = allow ]; then
            ufw allow "${item/-/:}/tcp"
            ufw allow "${item/-/:}/udp"
        else
            ufw delete allow "${item/-/:}/tcp" || true
            ufw delete allow "${item/-/:}/udp" || true
        fi
    done
}

firewall_install() {
    need_root
    local port ssh
    ssh=$(ssh_ports)
    if ! command -v ufw >/dev/null 2>&1; then
        command -v apt-get >/dev/null || die "ufw is for Debian and Ubuntu; use your distribution's own firewall"
        apt-get update -qq && apt-get install -y -qq ufw
    fi
    warn "Turning the firewall on closes every port not opened, your inbounds' too: open them after this."
    confirm "Open SSH, HTTP, HTTPS and the panel's ports, then turn the firewall on?" y || return 0
    for port in ${ssh//,/ } 80 443 $(setting_value port) $(setting_value subPort); do
        ufw allow "${port}/tcp"
    done
    ufw --force enable
}

firewall_menu() {
    local choice="" ports=""
    echo "  1. Install ufw and turn it on"
    echo "  2. List the rules"
    echo "  3. Open ports"
    echo "  4. Close ports"
    echo "  5. Turn the firewall on"
    echo "  6. Turn the firewall off"
    echo "  7. Firewall status"
    echo "  0. Back"
    read -rp "Choose: " choice || true
    case "$choice" in
        1) firewall_install ;;
        2) ufw status numbered ;;
        3) read -rp "Ports to open (80,443,2000-2100): " ports || true; ufw_ports allow "$ports" ;;
        4) read -rp "Ports to close (80,443,2000-2100): " ports || true; ufw_ports delete "$ports" ;;
        5) ufw --force enable ;;
        6) ufw disable ;;
        7) ufw status verbose ;;
    esac
}

# --- BBR ---

bbr() {
    need_root
    local conf="${SYSCTL_DIR}/99-bbr-manifold.conf" previous
    case "${1:-}" in
        enable)
            if [ "$(sysctl -n net.ipv4.tcp_congestion_control)" = bbr ]; then
                info "BBR is already on."
                return 0
            fi
            {
                echo "#$(sysctl -n net.core.default_qdisc):$(sysctl -n net.ipv4.tcp_congestion_control)"
                echo "net.core.default_qdisc = fq"
                echo "net.ipv4.tcp_congestion_control = bbr"
            } >"$conf"
            sysctl -p "$conf" >/dev/null
            ;;
        disable)
            [ -f "$conf" ] || die "BBR was not turned on here"
            previous=$(head -n 1 "$conf" | tr -d '#')
            sysctl -w net.core.default_qdisc="${previous%%:*}" >/dev/null
            sysctl -w net.ipv4.tcp_congestion_control="${previous#*:}" >/dev/null
            rm -f "$conf"
            ;;
        *) die "usage: manifold bbr enable|disable" ;;
    esac
    echo "TCP congestion control: $(sysctl -n net.ipv4.tcp_congestion_control)"
}

# --- tuning ---

# tune_targets: "key value" for a server that carries many users. The connection table takes at
# most about 40 MB per GB of memory; of a TCP buffer's three numbers only the last is meant.
tune_targets() {
    local table
    table=$(awk '/^MemTotal:/ { n = int($2 / 1024) * 128; print (n < 65536 ? 65536 : (n > 1048576 ? 1048576 : n)) }' "$MEMINFO")
    cat <<TARGETS
net.core.rmem_max 16777216
net.core.wmem_max 16777216
net.ipv4.tcp_rmem 16777216
net.ipv4.tcp_wmem 16777216
net.core.netdev_max_backlog 16384
net.core.somaxconn 4096
net.ipv4.tcp_max_syn_backlog 8192
net.ipv4.tcp_mtu_probing 1
net.netfilter.nf_conntrack_max ${table:-262144}
net.netfilter.nf_conntrack_udp_timeout_stream 180
TARGETS
}

# read_sysctl KEY: the running kernel's value, its numbers separated by single spaces.
read_sysctl() { sysctl -n "$1" 2>/dev/null | tr -s '\t ' ' '; }

bbr_available() {
    modprobe tcp_bbr >/dev/null 2>&1 || true
    read_sysctl net.ipv4.tcp_available_congestion_control | grep -qw bbr
}

tune() {
    # Applied before every other file in the folder, so whatever the admin sets elsewhere wins.
    local conf="${SYSCTL_DIR}/00-manifold-tune.conf" modules="${MODULES_DIR}/manifold-tune.conf"
    case "${1:-status}" in
        on)
            need_root
            tune_on "$conf" "$modules"
            ;;
        off)
            need_root
            tune_off "$conf" "$modules"
            ;;
        status) tune_status "$conf" ;;
        *) die "usage: manifold tune [on|off|status]" ;;
    esac
}

# The file is its own undo: "#was KEY VALUE" lines hold what each value was before the first run.
tune_on() {
    local conf="$1" modules="$2" key target now was new kept="" values="" bbr_line="" refused=""
    mkdir -p "$SYSCTL_DIR" "$MODULES_DIR"
    # Without its module loaded early, the kernel has no connection table to size at boot.
    modprobe nf_conntrack >/dev/null 2>&1 || true
    while read -r key target; do
        now=$(read_sysctl "$key") || continue
        [ -n "$now" ] || continue
        was=""
        [ ! -f "$conf" ] || was=$(sed -n "s/^#was ${key} //p" "$conf")
        new="$now"
        if [ "${now##* }" -lt "$target" ]; then
            new="$target"
            [ "$now" = "${now% *}" ] || new="${now% *} ${target}"
            if ! sysctl -w "${key}=${new}" >/dev/null 2>&1; then
                refused="${refused} ${key}"
                continue
            fi
        elif [ -z "$was" ]; then
            continue
        fi
        kept="${kept}#was ${key} ${was:-$now}"$'\n'
        values="${values}${key} = ${new}"$'\n'
    done < <(tune_targets)
    if [ -f "$conf" ] && grep -qx '#bbr' "$conf"; then
        bbr_line="#bbr"$'\n'
    elif [ "$(read_sysctl net.ipv4.tcp_congestion_control)" != bbr ] && bbr_available; then
        bbr enable >/dev/null
        bbr_line="#bbr"$'\n'
    fi
    if [ -n "$refused" ] && [ -z "${values}${bbr_line}" ]; then
        warn "This host does not let its kernel settings be changed, as in most containers. Nothing was tuned."
        return 0
    fi
    {
        echo "# Written by \"manifold tune on\"; \"manifold tune off\" puts back what it changed."
        printf '%s%s%s' "$bbr_line" "$kept" "$values"
    } >"$conf"
    echo nf_conntrack >"$modules"
    [ -z "$refused" ] || warn "This host does not let these be changed:${refused}"
    info "This server is tuned for VPN traffic. Undo it with: manifold tune off"
}

tune_off() {
    local conf="$1" modules="$2" key was set_to
    [ -f "$conf" ] || die "this server was not tuned here"
    while read -r _ key was; do
        set_to=$(sed -n "s/^${key} = //p" "$conf")
        # Somebody else's change since then is not ours to undo.
        [ "$(read_sysctl "$key")" = "$set_to" ] || continue
        sysctl -w "${key}=${was}" >/dev/null 2>&1 || warn "Could not put back ${key} = ${was}"
    done < <(grep '^#was ' "$conf" || true)
    if grep -qx '#bbr' "$conf" && [ -f "${SYSCTL_DIR}/99-bbr-manifold.conf" ]; then
        bbr disable >/dev/null
    fi
    rm -f "$conf" "$modules"
    info "The values from before the tuning are back."
}

tune_status() {
    local conf="$1" key target now mark
    if [ -f "$conf" ]; then
        info "This server is tuned for VPN traffic (undo: manifold tune off)"
    else
        warn "This server is not tuned for VPN traffic (do it: manifold tune on)"
    fi
    while read -r key target; do
        now=$(read_sysctl "$key") || continue
        [ -n "$now" ] || continue
        mark="${green}✓${plain}"
        [ "${now##* }" -ge "$target" ] || mark="${yellow}!${plain}"
        echo "${mark} ${key} = ${now}"
    done < <(tune_targets)
    echo "TCP congestion control: $(read_sysctl net.ipv4.tcp_congestion_control)"
}

# conntrack_state: "full|ok COUNT MAX", or nothing where no connections are tracked. From four
# fifths on, a burst of new users is enough to fill the table.
conntrack_state() {
    local count max
    count=$(read_sysctl net.netfilter.nf_conntrack_count) || return 0
    max=$(read_sysctl net.netfilter.nf_conntrack_max) || return 0
    [ -n "$count" ] && [ "${max:-0}" -gt 0 ] || return 0
    if [ $((count * 5)) -ge $((max * 4)) ]; then
        echo "full ${count} ${max}"
    else
        echo "ok ${count} ${max}"
    fi
}

# --- geo files ---

# update_geofiles DATASET: download Xray's geo files of one dataset into GEO_DIR.
update_geofiles() {
    local source suffix name dest tmp code failed=0
    case "$1" in
        main) source=Loyalsoldier/v2ray-rules-dat suffix="" ;;
        IR) source=chocolate4u/Iran-v2ray-rules suffix=_IR ;;
        RU) source=runetfreedom/russia-v2ray-rules-dat suffix=_RU ;;
        *) die "geo datasets are main, IR and RU" ;;
    esac
    for name in geoip geosite; do
        dest="${GEO_DIR}/${name}${suffix}.dat"
        tmp="${dest}.tmp.$$"
        if ! code=$(curl -sSfLR -o "$tmp" -z "$dest" -w '%{http_code}' \
            "https://github.com/${source}/releases/latest/download/${name}.dat"); then
            warn "${name}${suffix}.dat: download failed"
            failed=1
        elif [ "$code" = 304 ]; then
            echo "${name}${suffix}.dat: already up to date"
        elif [ -s "$tmp" ]; then
            mv -f "$tmp" "$dest"
            info "${name}${suffix}.dat: updated"
            GEO_UPDATED=1
        else
            warn "${name}${suffix}.dat: the download was empty"
            failed=1
        fi
        rm -f "$tmp"
    done
    return "$failed"
}

update_geo() {
    need_root
    local dataset failed=0
    GEO_UPDATED=0
    case "${1:-all}" in
        all) for dataset in main IR RU; do update_geofiles "$dataset" || failed=1; done ;;
        *) update_geofiles "$1" || failed=1 ;;
    esac
    if [ "$GEO_UPDATED" -eq 1 ] && systemctl is-active --quiet manifold 2>/dev/null; then
        systemctl reload manifold
        info "Xray restarts to read the new files."
    fi
    return "$failed"
}

geo_menu() {
    local choice=""
    echo "  1. Loyalsoldier (geoip.dat, geosite.dat)"
    echo "  2. chocolate4u (geoip_IR.dat, geosite_IR.dat)"
    echo "  3. runetfreedom (geoip_RU.dat, geosite_RU.dat)"
    echo "  4. All"
    echo "  0. Back"
    read -rp "Choose: " choice || true
    case "$choice" in
        1) update_geo main ;;
        2) update_geo IR ;;
        3) update_geo RU ;;
        4) update_geo all ;;
    esac
}

# --- backups ---

backup_now() {
    need_root
    local pass="" dir=/root
    read -rsp "Passphrase to seal it with [none]: " pass || true
    echo
    MANIFOLD_BACKUP_PASSPHRASE="$pass" "$BIN" backup create -out "$dir"
}

backup_restore() {
    need_root
    local file="" pass="" keep=true
    read -rp "Backup file: " file || true
    [ -r "$file" ] || die "cannot read ${file}"
    if [[ "$file" == *.enc ]]; then
        read -rsp "Its passphrase: " pass || true
        echo
    fi
    confirm "Keep this server's panel port, URL path and login?" y || keep=false
    confirm "Stop the panel and restore ${file}?" || return 0
    systemctl stop manifold
    if MANIFOLD_BACKUP_PASSPHRASE="$pass" "$BIN" backup restore -in "$file" -keep-access="$keep"; then
        systemctl start manifold
        info "Restored. Panel address: $(access_url)"
    else
        systemctl start manifold
        die "the restore failed; the panel was started again as it was"
    fi
}

backup_menu() {
    local choice=""
    echo "  1. Make a full backup now (into /root)"
    echo "  2. Restore a full backup"
    echo "  0. Back"
    read -rp "Choose: " choice || true
    case "$choice" in
        1) backup_now ;;
        2) backup_restore ;;
    esac
}

# --- logs and diagnosis ---

follow_log() {
    trap 'true' INT
    journalctl -u manifold -f -n 50 || true
    trap - INT
}

log_menu() {
    local choice=""
    echo "  1. Follow the log (Ctrl+C to stop)"
    echo "  2. Last 100 lines"
    echo "  3. Errors only"
    is_relay || echo "  4. IP limit bans"
    echo "  0. Back"
    read -rp "Choose: " choice || true
    case "$choice" in
        1) follow_log ;;
        2) journalctl -u manifold --no-pager -n 100 ;;
        3) journalctl -u manifold --no-pager -p err -n 50 ;;
        4) is_relay || show_banlog ;;
    esac
}

# doctor: check what most often keeps the panel from being reached, with the fix for each.
doctor() {
    local port cert listen pid problems=0 free state count max tunnels
    if ! systemctl is-active --quiet manifold 2>/dev/null; then
        echo "${red}✗${plain} The service is not running. Its last lines:"
        journalctl -u manifold --no-pager -n 15 2>/dev/null || true
        echo "  Fix the error above, then: manifold start"
        problems=$((problems + 1))
    else
        echo "${green}✓${plain} The service is running"
    fi
    port=$(setting_value port)
    pid=$(systemctl show manifold --property MainPID --value 2>/dev/null || echo 0)
    if [ -z "$port" ] || ! command -v ss >/dev/null 2>&1; then
        :
    elif [ "${pid:-0}" != 0 ] && ss -H -ltnp "sport = :${port}" 2>/dev/null | grep -q "pid=${pid},"; then
        echo "${green}✓${plain} The panel listens on port ${port}"
    else
        echo "${red}✗${plain} Nothing of the panel listens on port ${port}"
        ss -H -ltnp "sport = :${port}" 2>/dev/null | sed 's/^/  held by: /' || true
        echo "  Pick a free port: manifold port N"
        problems=$((problems + 1))
    fi
    listen=$("$BIN" setting -getListen 2>/dev/null | sed -n 's/^listenIP: //p')
    case "$listen" in
        "" | 0.0.0.0 | "::") ;;
        *)
            echo "${yellow}!${plain} The panel listens on ${listen} only; elsewhere it cannot be reached"
            echo "  Listen everywhere: manifold setting -listenIP 0.0.0.0 && manifold restart"
            ;;
    esac
    cert=$("$BIN" setting -getCert 2>/dev/null | sed -n 's/^cert: //p')
    if [ -n "$cert" ]; then
        if [ ! -r "$cert" ]; then
            echo "${red}✗${plain} The panel's certificate ${cert} is missing"
            echo "  Get one again (manifold cert issue -domain NAME) or serve plain HTTP (manifold cert -reset)"
            problems=$((problems + 1))
        elif command -v openssl >/dev/null 2>&1 && ! openssl x509 -in "$cert" -noout -checkend 0 >/dev/null 2>&1; then
            echo "${red}✗${plain} The panel's certificate has expired"
            echo "  Get one again (manifold cert issue -domain NAME) or serve plain HTTP (manifold cert -reset)"
            problems=$((problems + 1))
        else
            echo "${green}✓${plain} The panel's certificate is valid"
        fi
    fi
    if command -v ufw >/dev/null 2>&1 && ufw status 2>/dev/null | grep -q '^Status: active' &&
        [ -n "$port" ] && ! ufw status 2>/dev/null | grep -qE "^${port}(/tcp)?[[:space:]]"; then
        echo "${red}✗${plain} The firewall is on and port ${port} is not open in it"
        echo "  Open it: ufw allow ${port}/tcp"
        problems=$((problems + 1))
    fi
    if [ "$(db_kind)" = postgres ] && command -v psql >/dev/null 2>&1; then
        if pg_server_major "$(db_env DSN)" >/dev/null; then
            echo "${green}✓${plain} The panel's PostgreSQL server answers"
        else
            echo "${red}✗${plain} The panel's PostgreSQL server cannot be reached: $(dsn_label "$(db_env DSN)")"
            echo "  On this server, start it: systemctl start $(pg_service || echo postgresql); then: manifold restart"
            problems=$((problems + 1))
        fi
    fi
    free=$(df -Pk "$DATA_DIR" 2>/dev/null | awk 'NR == 2 { print $4 }')
    if [ -n "$free" ] && [ "$free" -lt 51200 ]; then
        echo "${red}✗${plain} Less than 50 MB free on the disk of ${DATA_DIR}: the database cannot grow"
        problems=$((problems + 1))
    fi
    read -r state count max <<<"$(conntrack_state)" || true
    case "$state" in
        full)
            echo "${red}✗${plain} The kernel tracks ${count} connections and has room for ${max}: once it is full, new"
            echo "  users cannot connect and everything seems slow. Enlarge it: manifold tune on"
            problems=$((problems + 1))
            ;;
        ok) echo "${green}✓${plain} The kernel tracks ${count} of at most ${max} connections" ;;
    esac
    if [ "$(dmesg 2>/dev/null | grep -c 'nf_conntrack: table full')" -gt 0 ]; then
        echo "${red}✗${plain} That table has been full since the server started, and packets were dropped"
        problems=$((problems + 1))
    fi
    if [ ! -f "${SYSCTL_DIR}/00-manifold-tune.conf" ]; then
        echo "${yellow}!${plain} The kernel is not set up for VPN traffic: manifold tune on"
    fi
    if command -v xl2tpd >/dev/null 2>&1 && ! modinfo l2tp_ppp >/dev/null 2>&1; then
        echo "${yellow}!${plain} This kernel cannot carry L2TP itself, so every packet goes through a program"
        echo "  On Ubuntu: apt install linux-modules-extra-$(uname -r)"
    fi
    if tunnels=$(run_tunnel list 2>&1); then
        if grep -qE '[[:space:]](down|error)[[:space:]]' <<<"$tunnels"; then
            echo "${red}✗${plain} A tunnel is down:"
            echo "  ${tunnels//$'\n'/$'\n'  }"
            problems=$((problems + 1))
        elif grep -q '^ID' <<<"$tunnels"; then
            echo "${green}✓${plain} Every tunnel is up or connecting"
        fi
    fi
    if [ "$problems" -eq 0 ]; then
        echo "Panel address: $(access_url)"
    fi
    return 0
}

recovery_menu() {
    local choice=""
    echo "  1. Turn off two-factor authentication"
    echo "  2. Remove the panel's certificate and serve plain HTTP"
    echo "  3. Listen on every address again"
    echo "  4. Make a new API token"
    echo "  5. Run the database migrations again"
    echo "  6. Look for what keeps the panel from being reached"
    echo "  0. Back"
    read -rp "Choose: " choice || true
    case "$choice" in
        1) reset_two_factor ;;
        2) cert_remove ;;
        3) listen_everywhere ;;
        4) new_api_token ;;
        5) need_root; systemctl stop manifold; "$BIN" migrate; systemctl start manifold ;;
        6) doctor ;;
    esac
}

# --- install, update, uninstall ---

# run_installer ARGS...: the installer that came with this install, or the latest one.
run_installer() {
    need_root
    local installer="${INSTALL_DIR}/install.sh" tmp
    if [ ! -f "$installer" ]; then
        tmp=$(mktemp)
        curl -fsSL -o "$tmp" "https://raw.githubusercontent.com/${REPO}/main/install.sh" ||
            die "cannot download the installer"
        installer="$tmp"
    fi
    bash "$installer" "$@"
}

update_version() {
    local tag=""
    read -rp "Version to install (as v0.12.0): " tag || true
    [[ "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "not a version: ${tag}"
    run_installer --version "$tag"
}

# remove_engine_files WIREGUARD_DIR IPSEC_CONFIG: delete what the panel wrote
# into folders it shares with other programs. All of it is rendered from the
# database, so a panel that is installed again writes it again.
remove_engine_files() {
    local config
    for config in "$1"/*.conf; do
        [ -f "$config" ] || continue
        if head -n 1 "$config" | grep -q '^# Managed by Manifold: inbound [0-9]*\.'; then
            rm -f "$config"
        fi
    done
    if [ -f "$2" ]; then
        rm -f "$2"
        swanctl --load-all --noprompt >/dev/null 2>&1 || true
    fi
}

# remove_tunnels takes down the tunnel links the panel made, which it leaves up
# across restarts, the groups' interface and the reply routing. $1 is /sys/class/net.
remove_tunnels() {
    local link alias pref rest
    [ ! -e "$1/mfgroups" ] || ip link del dev mfgroups 2>/dev/null || true
    for link in "$1"/mft*; do
        [ -e "$link/ifalias" ] || continue
        alias=$(cat "$link/ifalias" 2>/dev/null || true)
        case "$alias" in manifold-tunnel:*) ip link del dev "$(basename "$link")" 2>/dev/null || true ;; esac
    done
    while read -r pref rest; do
        case "$rest" in *"fwmark 0x4d46"*) ip rule del pref "${pref%:}" 2>/dev/null || true ;; esac
    done < <(ip rule show 2>/dev/null)
}

# remove_rules withdraws every table the panel names (manifold_ and an owner such as tg3)
# and every accept it tagged (manifold: and the owner), and nothing of anybody else's.
remove_rules() {
    local family table tool chain line
    local -a rule
    if command -v nft >/dev/null 2>&1; then
        while read -r _ family table; do
            [[ "$table" =~ ^manifold_[a-z0-9]+$ ]] || continue
            nft delete table "$family" "$table" 2>/dev/null || true
        done < <(nft list tables 2>/dev/null)
    fi
    for tool in iptables ip6tables; do
        command -v "$tool" >/dev/null 2>&1 || continue
        for chain in INPUT FORWARD; do
            while read -r line; do
                [[ "$line" =~ ^-A\ $chain\ .*--comment\ \"?manifold:[a-z0-9]+\"?\ -j\ ACCEPT$ ]] || continue
                read -ra rule <<<"${line//\"/}"
                "$tool" -w 5 -D "${rule[@]:1}" 2>/dev/null || true
            done < <("$tool" -w 5 -S "$chain" 2>/dev/null)
        done
    done
}

# remove_steers withdraws the steering of tunnel traffic into Xray: its table, rule and local route.
remove_steers() {
    local pref rest
    while read -r pref rest; do
        case "$rest" in *"fwmark 0x4d520000"*) ip rule del pref "${pref%:}" 2>/dev/null || true ;; esac
    done < <(ip rule show 2>/dev/null)
    ip route flush table 19900 2>/dev/null || true
    if command -v nft >/dev/null 2>&1; then
        nft delete table inet manifold_steer 2>/dev/null || true
    fi
}

# remove_limits withdraws the tables of the speed and IP limits.
remove_limits() {
    local table
    command -v nft >/dev/null 2>&1 || return 0
    for table in manifold_speed manifold_iplimit; do
        nft delete table inet "$table" 2>/dev/null || true
    done
}

uninstall() {
    need_root
    systemctl disable --now manifold 2>/dev/null || true
    [ ! -f "${SYSCTL_DIR}/00-manifold-tune.conf" ] || tune off || true
    rm -f /etc/systemd/system/manifold.service /usr/bin/manifold
    rm -rf "$(dirname "$UNIT_DROPIN")"
    systemctl daemon-reload
    rm -rf "$INSTALL_DIR"
    remove_engine_files /etc/wireguard /etc/swanctl/conf.d/manifold-l2tp.conf
    remove_tunnels /sys/class/net
    remove_rules
    remove_steers
    remove_limits
    if [ "${1:-}" = "--purge" ]; then
        local db
        db=$(db_kind)
        [ "$db" != postgres ] || db=$(dsn_label "$(db_env DSN)")
        rm -rf "$DATA_DIR" /var/log/manifold "$ENV_FILE"
        echo "Manifold and its data are removed."
        if [ "$db" != sqlite ]; then
            echo "Its PostgreSQL database is not: ${db}"
            echo "On this server, drop it with: runuser -u postgres -- dropdb ${PG_NAME}"
        fi
    else
        echo "Manifold is removed. Its data is kept in ${DATA_DIR}."
    fi
}

uninstall_menu() {
    confirm "Remove Manifold from this server?" || return 0
    if confirm "Also delete its database, settings and logs?"; then
        uninstall --purge
    else
        uninstall
    fi
    return "$MENU_DONE"
}

# --- the database ---

# db_env NAME: a database setting from the env file. MANIFOLD_ wins over XUI_, as in the panel.
db_env() {
    local value=""
    [ -r "$ENV_FILE" ] || return 0
    value=$(sed -n "s/^MANIFOLD_DB_$1=//p" "$ENV_FILE" | tail -n 1)
    [ -n "$value" ] || value=$(sed -n "s/^XUI_DB_$1=//p" "$ENV_FILE" | tail -n 1)
    value="${value%\"}"
    echo "${value#\"}"
}

db_kind() {
    case "$(db_env TYPE)" in
        postgres | postgresql | pg) echo postgres ;;
        *) echo sqlite ;;
    esac
}

# dsn_label DSN: the DSN without its password, fit to show.
dsn_label() {
    echo "$1" | sed -E 's#^(postgres(ql)?://[^:@/]+):[^@]*@#\1@#'
}

db_label() {
    if [ "$(db_kind)" = postgres ]; then
        echo "PostgreSQL ($(dsn_label "$(db_env DSN)"))"
    else
        echo "SQLite (${DB_FILE})"
    fi
}

# write_db_env sqlite | postgres DSN: the database the panel opens on its next start.
write_db_env() {
    [ -f "$ENV_FILE" ] || install -m 600 /dev/null "$ENV_FILE"
    sed -i -E '/^(MANIFOLD|XUI)_DB_(TYPE|DSN)=/d' "$ENV_FILE"
    if [ "$1" = postgres ]; then
        printf 'MANIFOLD_DB_TYPE=postgres\nMANIFOLD_DB_DSN=%s\n' "$2" >>"$ENV_FILE"
    fi
    chmod 600 "$ENV_FILE"
}

# pg_with_dsn DSN COMMAND...: run a PostgreSQL client on DSN with the password in
# the environment, not on the command line every user can read.
pg_with_dsn() {
    local dsn="$1" pass
    shift
    pass=$(echo "$dsn" | sed -nE 's#^postgres(ql)?://[^:@/]+:([^@]*)@.*#\2#p')
    pass=$(printf '%b' "${pass//%/\\x}")
    PGPASSWORD="$pass" "$@" "$(dsn_label "$dsn")"
}

# pg_server_major DSN: the major version of the server DSN names.
pg_server_major() {
    local num
    num=$(pg_with_dsn "$1" psql -XtAq -c 'SHOW server_version_num' -d 2>/dev/null) || return 1
    [[ "$num" =~ ^[0-9]+$ ]] || return 1
    echo $((num / 10000))
}

pg_tool_major() {
    "$1" --version 2>/dev/null | grep -oE '[0-9]+' | head -n 1
}

pkg_manager() {
    local manager
    for manager in apt-get dnf yum zypper pacman; do
        if command -v "$manager" >/dev/null 2>&1; then
            echo "$manager"
            return 0
        fi
    done
    return 1
}

# pgdg_repo MANAGER: the PostgreSQL project's repository, which has every major version.
pgdg_repo() {
    local elver
    case "$1" in
        apt-get)
            ls /etc/apt/sources.list.d/pgdg.* >/dev/null 2>&1 && return 0
            apt-get install -y -qq postgresql-common ca-certificates gnupg >/dev/null 2>&1 &&
                /usr/share/postgresql-common/pgdg/apt.postgresql.org.sh -y >/dev/null 2>&1
            ;;
        dnf | yum)
            ls /etc/yum.repos.d/pgdg-redhat-all.repo >/dev/null 2>&1 && return 0
            elver=$(rpm -E '%{rhel}' 2>/dev/null)
            [[ "$elver" =~ ^[0-9]+$ ]] || return 1
            "$1" install -y -q "https://download.postgresql.org/pub/repos/yum/reporpms/EL-${elver}-$(uname -m)/pgdg-redhat-repo-latest.noarch.rpm" >/dev/null 2>&1 || return 1
            "$1" -qy module disable postgresql >/dev/null 2>&1 || true
            ;;
        *) return 1 ;;
    esac
}

# pg_install_client [MAJOR]: pg_dump, pg_restore and psql, which the panel backs up and restores with.
pg_install_client() {
    need_root
    local major="${1:-}" manager
    if [ -z "$major" ] && [ "$(db_kind)" = postgres ]; then
        major=$(pg_server_major "$(db_env DSN)" || true)
    fi
    [ -n "$major" ] || major="$PG_MAJOR"
    [[ "$major" =~ ^[0-9]+$ ]] || die "not a PostgreSQL major version: ${major}"
    manager=$(pkg_manager) || die "found no package manager to install the PostgreSQL client with"
    info "Installing the PostgreSQL ${major} client tools (pg_dump, pg_restore, psql)"
    case "$manager" in
        apt-get)
            export DEBIAN_FRONTEND=noninteractive
            apt-get update -qq >/dev/null 2>&1 || true
            if ! { pgdg_repo apt-get && apt-get install -y -qq "postgresql-client-${major}" >/dev/null 2>&1; }; then
                apt-get install -y -qq postgresql-client >/dev/null 2>&1 || die "could not install postgresql-client"
            fi
            ;;
        dnf | yum)
            if ! { pgdg_repo "$manager" && "$manager" install -y -q "postgresql${major}" >/dev/null 2>&1; }; then
                "$manager" install -y -q postgresql >/dev/null 2>&1 || die "could not install the postgresql package"
            fi
            ;;
        zypper) zypper --non-interactive --quiet install postgresql >/dev/null 2>&1 || die "could not install postgresql" ;;
        pacman) pacman -Sy --noconfirm --needed postgresql >/dev/null 2>&1 || die "could not install postgresql" ;;
    esac
    if [ "$(pg_tool_major pg_dump)" -lt "$major" ] 2>/dev/null; then
        warn "pg_dump is $(pg_tool_major pg_dump) here, older than the server's ${major}: backups of the panel will fail until it is ${major} or newer"
    fi
}

# pg_service: the systemd unit of the PostgreSQL server on this machine.
pg_service() {
    local unit
    for unit in postgresql.service $(systemctl list-unit-files --no-legend 'postgresql-*.service' 2>/dev/null | awk '{ print $1 }'); do
        if systemctl cat "$unit" >/dev/null 2>&1; then
            echo "${unit%.service}"
            return 0
        fi
    done
    return 1
}

# pg_sql SQL: one statement as the server's superuser, answered unaligned. It goes in by the input:
# the one that makes the panel's role holds its password.
pg_sql() {
    (cd / && runuser -u postgres -- psql -XtAq -v ON_ERROR_STOP=1 -f - <<<"$1;")
}

pg_local_ready() {
    command -v psql >/dev/null 2>&1 && pg_sql 'SELECT 1' >/dev/null 2>&1
}

# pg_install_server: PostgreSQL on this machine, running and started at boot.
pg_install_server() {
    local manager service=postgresql
    manager=$(pkg_manager) || die "found no package manager to install PostgreSQL with"
    info "Installing PostgreSQL"
    case "$manager" in
        apt-get)
            export DEBIAN_FRONTEND=noninteractive
            apt-get update -qq >/dev/null 2>&1 || true
            if ! { pgdg_repo apt-get && apt-get install -y -qq "postgresql-${PG_MAJOR}" >/dev/null 2>&1; }; then
                warn "PostgreSQL ${PG_MAJOR} is not available here; installing the distribution's PostgreSQL"
                apt-get install -y -qq postgresql >/dev/null 2>&1 || die "could not install PostgreSQL"
            fi
            ;;
        dnf | yum)
            if pgdg_repo "$manager" && "$manager" install -y -q "postgresql${PG_MAJOR}-server" >/dev/null 2>&1; then
                service="postgresql-${PG_MAJOR}"
                [ -f "/var/lib/pgsql/${PG_MAJOR}/data/PG_VERSION" ] ||
                    "/usr/pgsql-${PG_MAJOR}/bin/postgresql-${PG_MAJOR}-setup" initdb >/dev/null || die "could not create the PostgreSQL cluster"
            else
                "$manager" install -y -q postgresql-server >/dev/null 2>&1 || die "could not install PostgreSQL"
                [ -f /var/lib/pgsql/data/PG_VERSION ] || postgresql-setup --initdb >/dev/null || die "could not create the PostgreSQL cluster"
            fi
            ;;
        zypper) zypper --non-interactive --quiet install postgresql-server >/dev/null 2>&1 || die "could not install PostgreSQL" ;;
        pacman)
            pacman -Sy --noconfirm --needed postgresql >/dev/null 2>&1 || die "could not install PostgreSQL"
            [ -f /var/lib/postgres/data/PG_VERSION ] ||
                (cd / && runuser -u postgres -- initdb -D /var/lib/postgres/data >/dev/null) || die "could not create the PostgreSQL cluster"
            ;;
    esac
    systemctl enable --now "$service" >/dev/null 2>&1 || die "PostgreSQL did not start; see: journalctl -u ${service}"
    for _ in $(seq 1 30); do
        pg_local_ready && return 0
        sleep 1
    done
    die "PostgreSQL does not answer; see: journalctl -u ${service}"
}

# pg_allow_password_login: some distributions only let local system users in
# (ident); the panel signs in with its password.
pg_allow_password_login() {
    local hba
    hba=$(pg_sql 'SHOW hba_file')
    [ -f "$hba" ] || return 0
    grep -qE "^host[[:space:]]+${PG_NAME}[[:space:]]+${PG_NAME}[[:space:]]" "$hba" && return 0
    {
        echo "# Added by Manifold: the panel signs in to its database with a password."
        echo "host    ${PG_NAME}    ${PG_NAME}    127.0.0.1/32    md5"
        echo "host    ${PG_NAME}    ${PG_NAME}    ::1/128         md5"
        cat "$hba"
    } >"${hba}.manifold"
    cat "${hba}.manifold" >"$hba"
    rm -f "${hba}.manifold"
    pg_sql 'SELECT pg_reload_conf()' >/dev/null
}

# pg_create_database: the panel's own role and database on the local server, with
# a new password; prints the DSN.
pg_create_database() {
    local pass owner port
    pass=$(openssl rand -hex 16 2>/dev/null || random_string 32)
    owner=$(pg_sql "SELECT pg_catalog.pg_get_userbyid(datdba) FROM pg_database WHERE datname = '${PG_NAME}'")
    if [ -n "$owner" ] && [ "$owner" != "$PG_NAME" ]; then
        die "a database named ${PG_NAME} already exists and belongs to ${owner}"
    fi
    if [ -n "$(pg_sql "SELECT 1 FROM pg_roles WHERE rolname = '${PG_NAME}'")" ]; then
        pg_sql "ALTER ROLE ${PG_NAME} WITH LOGIN PASSWORD '${pass}'" >/dev/null
    else
        pg_sql "CREATE ROLE ${PG_NAME} WITH LOGIN PASSWORD '${pass}'" >/dev/null
    fi
    [ -n "$owner" ] || pg_sql "CREATE DATABASE ${PG_NAME} OWNER ${PG_NAME}" >/dev/null
    pg_allow_password_login
    port=$(pg_sql 'SHOW port')
    echo "postgres://${PG_NAME}:${pass}@127.0.0.1:${port}/${PG_NAME}?sslmode=disable"
}

# pg_ensure_client DSN: client tools at least as new as the server, which pg_dump requires.
pg_ensure_client() {
    local major
    command -v psql >/dev/null 2>&1 || pg_install_client
    major=$(pg_server_major "$1") || die "cannot connect to $(dsn_label "$1")"
    if ! command -v pg_dump >/dev/null 2>&1 || ! command -v pg_restore >/dev/null 2>&1 ||
        [ "$(pg_tool_major pg_dump)" -lt "$major" ]; then
        pg_install_client "$major"
    fi
}

# order_after_local_server: at boot the panel starts after the PostgreSQL server
# it runs on, instead of failing until that server is up.
order_after_local_server() {
    local unit
    unit=$(pg_service) || return 0
    mkdir -p "$(dirname "$UNIT_DROPIN")"
    printf '[Unit]\nAfter=%s.service\nWants=%s.service\n' "$unit" "$unit" >"$UNIT_DROPIN"
    systemctl daemon-reload
}

drop_server_order() {
    [ -e "$UNIT_DROPIN" ] || return 0
    rm -f "$UNIT_DROPIN"
    rmdir "$(dirname "$UNIT_DROPIN")" 2>/dev/null || true
    systemctl daemon-reload
}

# panel_start_checked: start the panel and see it stay up.
panel_start_checked() {
    systemctl start manifold || return 1
    sleep 3
    systemctl is-active --quiet manifold
}

# db_to_postgres [DSN] [--yes] [--no-start]: the panel moves onto PostgreSQL, a server set up here
# unless DSN, or MANIFOLD_MIGRATE_DSN, names one. A panel without a database just gets the setting.
db_to_postgres() {
    need_root
    local dsn="${MANIFOLD_MIGRATE_DSN:-}" ask=1 start=1 choice="" was_running=0
    while [ $# -gt 0 ]; do
        case "$1" in
            --yes) ask=0 ;;
            --no-start) start=0 ;;
            *) dsn="$1" ;;
        esac
        shift
    done
    [ -t 0 ] || ask=0
    [ "$(db_kind)" != postgres ] || die "the panel already runs on PostgreSQL: $(db_label)"
    if [ -z "$dsn" ] && [ "$ask" -eq 1 ]; then
        echo "  1. Install PostgreSQL on this server (recommended)"
        echo "  2. Use a PostgreSQL server you already have"
        read -rp "Choose [1]: " choice || true
        if [ "$choice" = 2 ]; then
            read -rp "Its DSN (postgres://user:password@host:5432/database?sslmode=disable): " dsn || true
            [ -n "$dsn" ] || die "no DSN given"
        fi
    fi
    if [ -n "$dsn" ]; then
        [[ "$dsn" =~ ^postgres(ql)?://[^/]+/[^/?]+ ]] || die "not a PostgreSQL DSN: postgres://user:password@host:5432/database?sslmode=disable"
    fi
    if [ "$ask" -eq 1 ]; then
        echo "The panel stops while its data is copied into PostgreSQL, and starts again on it."
        echo "Its SQLite database is kept in ${DB_FILE}; panel tables already in the PostgreSQL database are replaced."
        confirm "Continue?" || return 0
    fi
    if [ -z "$dsn" ]; then
        pg_local_ready || pg_install_server
        dsn=$(pg_create_database)
        order_after_local_server
    fi
    pg_ensure_client "$dsn"
    if systemctl is-active --quiet manifold 2>/dev/null; then
        was_running=1
        systemctl stop manifold
    fi
    if [ -f "$DB_FILE" ] && ! MANIFOLD_MIGRATE_DSN="$dsn" "$BIN" migrate-db; then
        [ "$was_running" -eq 0 ] || systemctl start manifold
        die "the copy into PostgreSQL failed; the panel still runs on SQLite"
    fi
    write_db_env postgres "$dsn"
    [ "$start" -eq 1 ] || return 0
    if ! panel_start_checked; then
        write_db_env sqlite
        drop_server_order
        systemctl restart manifold || true
        die "the panel did not start on PostgreSQL, so it is back on SQLite; see: journalctl -u manifold -n 50"
    fi
    info "The panel runs on PostgreSQL: $(db_label)"
}

# db_to_sqlite [--yes]: the panel's PostgreSQL data copied into a new SQLite file,
# and the panel on it. The SQLite file it had before is kept beside it.
db_to_sqlite() {
    need_root
    local ask=1 dsn copy="${DB_FILE}.from-postgres" old="" ext was_running=0
    [ "${1:-}" != --yes ] || ask=0
    [ -t 0 ] || ask=0
    [ "$(db_kind)" = postgres ] || die "the panel already runs on SQLite: $(db_label)"
    dsn=$(db_env DSN)
    if [ "$ask" -eq 1 ]; then
        echo "The panel stops while its data is copied out of PostgreSQL, and starts again on SQLite."
        echo "The PostgreSQL database is left as it is."
        confirm "Continue?" || return 0
    fi
    rm -f "$copy"
    if systemctl is-active --quiet manifold 2>/dev/null; then
        was_running=1
        systemctl stop manifold
    fi
    if ! "$BIN" migrate-db --to-sqlite "$copy"; then
        rm -f "$copy"
        [ "$was_running" -eq 0 ] || systemctl start manifold
        die "the copy out of PostgreSQL failed; the panel still runs on it"
    fi
    if [ -e "$DB_FILE" ]; then
        old="${DB_FILE}.before-$(date +%Y%m%d-%H%M%S)"
        for ext in "" -wal -shm; do
            [ ! -e "${DB_FILE}${ext}" ] || mv "${DB_FILE}${ext}" "${old}${ext}"
        done
    fi
    mv "$copy" "$DB_FILE"
    chmod 600 "$DB_FILE"
    write_db_env sqlite
    drop_server_order
    if ! panel_start_checked; then
        systemctl stop manifold || true
        for ext in "" -wal -shm; do
            [ ! -e "${DB_FILE}${ext}" ] || mv "${DB_FILE}${ext}" "${copy}${ext}"
            [ -z "$old" ] || [ ! -e "${old}${ext}" ] || mv "${old}${ext}" "${DB_FILE}${ext}"
        done
        write_db_env postgres "$dsn"
        systemctl restart manifold || true
        die "the panel did not start on SQLite, so it is back on PostgreSQL; see: journalctl -u manifold -n 50"
    fi
    info "The panel runs on SQLite: ${DB_FILE}"
    [ -z "$old" ] || echo "The SQLite database it had before is kept as ${old}."
    echo "The PostgreSQL database is unchanged: $(dsn_label "$dsn")"
}

db_status() {
    local dsn tool unit major
    echo "Database: $(db_label)"
    if [ "$(db_kind)" = postgres ]; then
        dsn=$(db_env DSN)
        if ! command -v psql >/dev/null 2>&1; then
            echo "${yellow}psql is not installed, so the server cannot be checked: manifold db client${plain}"
        elif major=$(pg_server_major "$dsn"); then
            echo "Server: ${green}reachable${plain}, PostgreSQL ${major}"
        else
            echo "Server: ${red}cannot be reached${plain}"
        fi
    fi
    for tool in pg_dump pg_restore psql; do
        if command -v "$tool" >/dev/null 2>&1; then
            echo "${tool}: $(pg_tool_major "$tool")"
        elif [ "$(db_kind)" = postgres ]; then
            echo "${tool}: ${red}not installed${plain} (the panel's backups and restores need it: manifold db client)"
        fi
    done
    if unit=$(pg_service); then
        echo "Local PostgreSQL server: $(systemctl is-active "$unit" 2>/dev/null || true) (${unit})"
    fi
}

pg_restart() {
    need_root
    local unit
    unit=$(pg_service) || die "no PostgreSQL server is installed on this machine"
    systemctl restart "$unit"
    info "PostgreSQL (${unit}) restarted."
}

pg_log() {
    local unit
    unit=$(pg_service) || die "no PostgreSQL server is installed on this machine"
    journalctl -u "$unit" --no-pager -n 100
}

db_menu() {
    local choice="" kind
    kind=$(db_kind)
    echo "  Database: $(db_label)"
    if [ "$kind" = postgres ]; then
        echo "  1. Switch to SQLite"
    else
        echo "  1. Switch to PostgreSQL"
    fi
    echo "  2. Status"
    echo "  3. Install or update the PostgreSQL client tools"
    echo "  4. Restart the local PostgreSQL server"
    echo "  5. Local PostgreSQL log"
    echo "  0. Back"
    read -rp "Choose: " choice || true
    case "$choice" in
        1) if [ "$kind" = postgres ]; then db_to_sqlite; else db_to_postgres; fi ;;
        2) db_status ;;
        3) pg_install_client ;;
        4) pg_restart ;;
        5) pg_log ;;
    esac
}

db_command() {
    local sub="${1:-status}"
    [ $# -eq 0 ] || shift
    case "$sub" in
        status) db_status ;;
        postgres) db_to_postgres "$@" ;;
        sqlite) db_to_sqlite "$@" ;;
        client) pg_install_client "$@" ;;
        *) die "usage: manifold db [status | postgres [DSN] | sqlite | client [MAJOR]]" ;;
    esac
}

# --- the relay ---

is_relay() {
    [ -f "$ENV_FILE" ] && grep -q '^MANIFOLD_EDITION=tunnel$' "$ENV_FILE"
}

product_name() {
    if is_relay; then echo "Manifold Relay"; else echo "Manifold"; fi
}

# run_tunnel ARGS: the panel's tunnel command, from where the service runs, since it
# finds BackPack's files under the relative bin folder as the service does.
run_tunnel() {
    (
        cd "$INSTALL_DIR" 2>/dev/null || true
        "$BIN" tunnel "$@"
    )
}

tunnel_list() {
    need_root
    run_tunnel list
}

tunnel_import() {
    local code=""
    need_root
    read -rp "Pairing code (from the tunnel's share button on the other panel): " code || true
    [ -n "$code" ] || die "no code given"
    run_tunnel import - <<<"$code"
}

# relay_token makes the tunnel-scoped token a Manifold panel manages this relay's tunnels with.
relay_token() {
    local out token
    need_root
    confirm "Make a new token for your Manifold panel? One made before stops working" y || return 0
    out=$("$BIN" setting -getApiToken -tokenName main-panel -tokenScope tunnel 2>&1) || die "$out"
    token=$(sed -n 's/^apiToken: //p' <<<"$out")
    [ -n "$token" ] || die "$out"
    echo "Relay token: ${green}${token}${plain}"
    echo "On your Manifold panel: Tunnels → Relays → add this relay's address and this token:"
    echo "  $(access_url)"
}

# --- the menu ---

# panel_menu and relay_menu list the entries, "label|action"; "-" draws a rule.
panel_menu() {
    cat <<'MENU'
Update|menu_update
Install a specific version|menu_update_version
Uninstall|uninstall_menu
-
Reset Username & Password|reset_login
Reset Web Base Path|reset_path
Reset Settings|reset_settings
Change Port|change_port
View Current Settings|show_settings
-
Start|service_start
Stop|service_stop
Restart|service_restart
Restart Xray|restart_xray
Check Status|service_status
Logs|log_menu
-
Enable Autostart|service_enable
Disable Autostart|service_disable
-
Doctor: why can't I reach the panel?|doctor
SSL Certificate Management|cert_menu
IP Limit Management|iplimit_menu
Firewall Management|firewall_menu
SSH Port Forwarding|ssh_forwarding
Recovery (2FA, certificate, listen, token)|recovery_menu
Backup & Restore|backup_menu
-
BBR|bbr_menu
Update Geo Files|geo_menu
Tunnels: state of each end|tunnel_list
Database: SQLite or PostgreSQL|db_menu
Tune the kernel for VPN traffic|tune_menu
MENU
}

relay_menu() {
    cat <<'MENU'
Update|menu_update
Install a specific version|menu_update_version
Uninstall|uninstall_menu
-
Reset Username & Password|reset_login
Reset Web Base Path|reset_path
Reset Settings|reset_settings
Change Port|change_port
View Current Settings|show_settings
-
Start|service_start
Stop|service_stop
Restart|service_restart
Check Status|service_status
Logs|log_menu
-
Enable Autostart|service_enable
Disable Autostart|service_disable
-
Tunnels: state of each end|tunnel_list
Tunnels: import a pairing code|tunnel_import
Token for your Manifold panel|relay_token
Doctor: why can't I reach the relay?|doctor
-
SSL Certificate Management|cert_menu
Firewall Management|firewall_menu
SSH Port Forwarding|ssh_forwarding
Recovery (2FA, certificate, listen)|recovery_menu
Backup & Restore|backup_menu
BBR|bbr_menu
Database: SQLite or PostgreSQL|db_menu
Tune the kernel for VPN traffic|tune_menu
MENU
}

menu_entries() {
    if is_relay; then relay_menu; else panel_menu; fi
}

menu_update() {
    run_installer
    return "$MENU_DONE"
}

menu_update_version() {
    update_version
    return "$MENU_DONE"
}

service_start() { need_root; systemctl start manifold; show_status; }
service_stop() { need_root; systemctl stop manifold; show_status; }
service_restart() { need_root; systemctl restart manifold; show_status; }
service_status() { systemctl status manifold --no-pager || true; }
service_enable() { need_root; systemctl enable manifold; }
service_disable() { need_root; systemctl disable manifold; }

bbr_menu() {
    local choice=""
    read -rp "  1. Enable BBR   2. Disable BBR   0. Back: " choice || true
    case "$choice" in
        1) bbr enable ;;
        2) bbr disable ;;
    esac
}

tune_menu() {
    local choice=""
    tune status
    read -rp "  1. Tune this server   2. Undo it   0. Back: " choice || true
    case "$choice" in
        1) tune on ;;
        2) tune off ;;
    esac
}

MENU_WIDTH=51

# menu_line TEXT [NUMBER]: one row of the box, the number in green.
menu_line() {
    local text="$1" num="${2:-}" pad
    if [ -n "$num" ]; then
        pad=$((MENU_WIDTH - 4 - ${#num} - ${#text}))
        printf '│  %s%s.%s %s%*s│\n' "$green" "$num" "$plain" "$text" "$pad" ""
    else
        pad=$((MENU_WIDTH - 2 - ${#text}))
        printf '│  %s%s%s%*s│\n' "$green" "$text" "$plain" "$pad" ""
    fi
}

menu_rule() {
    local fill="$2" end="$3" i line="$1"
    for ((i = 0; i < MENU_WIDTH; i++)); do line+="$fill"; done
    echo "${line}${end}"
}

print_menu() {
    local entry n=0
    echo
    menu_rule "╔" "─" "╗"
    menu_line "$(product_name) Management"
    menu_line "Exit" 0
    menu_rule "│" "─" "│"
    while IFS= read -r entry; do
        if [ "$entry" = - ]; then
            menu_rule "│" "─" "│"
        else
            n=$((n + 1))
            menu_line "${entry%%|*}" "$n"
        fi
    done < <(menu_entries)
    menu_rule "╚" "─" "╝"
}

# menu_count: the highest number the menu offers.
menu_count() {
    menu_entries | grep -cv '^-$'
}

menu_action() {
    local action
    action=$(menu_entries | grep -v '^-$' | sed -n "${1}p" | cut -d'|' -f2)
    if [[ ! "$1" =~ ^[0-9]+$ ]] || [ -z "$action" ]; then
        warn "Choose a number from 0 to $(menu_count)."
        return 0
    fi
    "$action"
}

# run_action ARGS...: one menu action, in a subshell so a failure returns to the menu,
# with its exit status in ACTION_STATUS. Never call it under || or if: that turns off -e.
run_action() {
    set +e
    (
        set -e
        "$@"
    )
    ACTION_STATUS=$?
    set -e
}

show_menu() {
    need_root
    local num=""
    while true; do
        print_menu
        show_status
        echo
        read -rp "Please enter your selection [0-$(menu_count)]: " num || exit 0
        [ "$num" = 0 ] && exit 0
        echo
        run_action menu_action "$num"
        [ "$ACTION_STATUS" -eq "$MENU_DONE" ] && exit 0
        [ "$ACTION_STATUS" -eq 0 ] || warn "That did not finish (exit ${ACTION_STATUS})."
        read -rp "Press Enter to return to the menu..." _ || exit 0
    done
}

main() {
    if [ $# -eq 0 ]; then
        if [ -t 0 ]; then
            show_menu
        else
            usage
        fi
        return 0
    fi
    local cmd="$1"
    shift
    case "$cmd" in
        start | stop | restart | enable | disable)
            need_root
            systemctl "$cmd" manifold
            ;;
        restart-xray) restart_xray ;;
        status) systemctl status manifold --no-pager ;;
        log)
            if [ "${1:-}" = "-f" ]; then
                journalctl -u manifold -f
            else
                journalctl -u manifold --no-pager -n "${1:-100}"
            fi
            ;;
        banlog) show_banlog ;;
        doctor) doctor ;;
        settings) show_settings ;;
        login) set_login "$@" ;;
        port) apply_setting -port "${1:?usage: manifold port N}" ;;
        path) apply_setting -webBasePath "${1:?usage: manifold path /p/}" ;;
        cert)
            need_root
            "$BIN" cert "$@"
            restart_if_running
            ;;
        setting | migrate-db | backup | migrate) "$BIN" "$cmd" "$@" ;;
        tunnel) run_tunnel "$@" ;;
        relay-token) relay_token ;;
        db) db_command "$@" ;;
        version) "$BIN" -v ;;
        iplimit) iplimit "$@" ;;
        bbr) bbr "$@" ;;
        tune) tune "$@" ;;
        geo) update_geo "$@" ;;
        update-all-geofiles) update_geo all ;;
        update) run_installer "$@" ;;
        uninstall) uninstall "$@" ;;
        menu) show_menu ;;
        help | -h | --help) usage ;;
        *) die "unknown command: ${cmd} (see: manifold help)" ;;
    esac
}

if [ -z "${BASH_SOURCE[0]:-}" ] || [ "${BASH_SOURCE[0]}" = "$0" ]; then
    main "$@"
fi
