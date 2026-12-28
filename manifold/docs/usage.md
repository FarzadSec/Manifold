# Using Manifold

This guide covers what the panel does today.

## Sign in

Open the address the installer printed and sign in with the login it showed. `manifold settings` prints the port and URL path again, and `manifold login` sets a new login. Then, under Panel Settings:

1. Change the username and password.
2. Turn on two-factor login.
3. Set a certificate, or put the panel behind a reverse proxy with TLS, before using it over the public internet.

## The pages

| Page | What it is for |
|---|---|
| Overview | State of the server and of the proxy core |
| Inbounds | The entry points clients connect to: a protocol on a port, with its transport and security |
| Clients | Customer accounts: traffic quota, expiry date, and the inbounds each one may use |
| Groups | Sets of clients, for acting on many accounts at once |
| Nodes | Other servers running Manifold that this panel controls |
| Hosts | The addresses and domains that links and subscriptions send clients to |
| Tunnels | Links between this server and a relay, and the ports the relay forwards here |
| Live traffic | What every inbound and the fastest users pass right now |
| Xray Configs | Core settings, routing rules and outbounds |
| Panel Settings | Panel address and certificate, login, subscription server, notifications, API tokens |
| API Docs | Reference for the panel's HTTP API |

## Selling an account: the basic flow

1. **Create an inbound** on the Inbounds page: choose the protocol, the port, and the transport and security settings. Open that port in the firewall.
2. **Create a client** on the Clients page: give it a traffic quota and an expiry date, and choose the inbounds it may use. One client can use several inbounds; its quota and expiry are shared across all of them. Its name (email) may hold letters of any script, digits, emoji and symbols, but no spaces, control characters, quotes (`"`, `'` or the backquote) or `/ \ < >`; a name stored by an older version keeps working, and the further accounts of a service named so are named after it with those characters as `-`.
3. **Hand over the access**: either the share link or QR code of one inbound, or the client's subscription URL, which follows later changes. Opened in a browser it shows every inbound the client may use. A proxy app such as v2rayNG, v2rayN, NekoBox, Hiddify, Streisand or Clash gets only the proxies from it: WireGuard, OpenVPN and L2TP are never put in its list.
4. **Renew** by raising the quota, moving the expiry date or resetting the used traffic.

A client whose quota is used up or whose expiry date has passed stops working on all of its inbounds until it is renewed. The panel ends the client's open connections too, and nobody else's. A client connected over UDP (Hysteria 2, mKCP, XHTTP over HTTP/3, Shadowsocks UDP) can only be ended by restarting Xray, which interrupts every V2Ray user for a moment. **End Connections of Disabled Clients** in the settings turns this off; the client's open connections then last until they end by themselves.

## Limits on a client

- **Speed limit** caps a client in Mbps, in each direction, on every engine: Xray (VLESS, VMess, Trojan, Shadowsocks, Hysteria and the embedded AmneziaWG and TUIC that ride it), OpenVPN, L2TP, WireGuard and browsers. It applies on each server separately: 20 Mbps lets the client use 20 Mbps on every server it is connected to. All of a client's connections on one server share the one budget, except that browsers have a budget of their own, one for all the Browser inbounds of the server, and a change reaches connections that are already open within a few seconds. A limit set for a V2Ray user applies to new connections within about 10 seconds; those that are already open keep their speed until the app opens new ones, which it does all the time. Changing a limit that was already there reaches open connections too.
- **IP limit** is the number of simultaneous addresses on Xray inbounds. The panel enforces it with nftables: the oldest surplus address is shut out of the client's inbounds for ten minutes. If you installed the Fail2ban jail (`manifold iplimit install`), Fail2ban does it instead, for the time you set there. Addresses of your own relays, tunnels and nodes are never counted, nor is an address that three or more clients use at once, since everybody behind a relay without **Keep each user's address** arrives from it: there the IP limit has no effect. Behind the shared port or as a fallback, the address is blocked at the public port, so it also loses the other services on that port for ten minutes. Behind a CDN, or a proxy that hands on the customer's address, the server's firewall sees only the proxy: the limit counts but cannot block, and the client's window says "could not be blocked". A client on an inbound with **Real client IP** switched on is disconnected and never shut out by address, since Xray takes the address from a header that the customer can write himself; the same goes for Cloudflare's own addresses and for the proxies named as trusted in the panel's settings. For the count to be right behind Cloudflare as well, switch on **Remove visitor IP headers** there (Rules → Managed Transforms), which leaves in the header only the address Cloudflare saw, add `CF-Ray` to the inbound's trusted headers in place of `CF-Connecting-IP`, which that switch removes, and let nobody but Cloudflare's address ranges reach the port. All IPv6 addresses of one /64 network count as one device. On Browser inbounds the IP limit holds an account that has no user limit, such as one of a plan sold by its IP limit alone: see [Browser](#browser-the-dt-connect-extension-by-itself). **If you had set IP limits on a server without Fail2ban, they were not enforced until now; they are from this version on.** Look through them before you update, or set them to 0.
- **User limit** is the number of connections an account may hold at once, counted together over OpenVPN, L2TP, WireGuard and browsers on every inbound and every node (see Several servers). Lowering it cuts the newest connections. A customer whose phone changed networks is let back in after about 15 to 25 seconds, once the panel has made sure that the old connection is dead; an app that gives up after a few seconds and dials again, after about 15 to 30. Another person is refused while the first is connected. Two devices that use the same WireGuard key at the same location are not told apart, and neither is blocked. The form shows each limit only when the user is on an inbound that enforces it.
- **Device limit (HWID)** is the number of devices that may load the subscription into an app or sign in to the DT Connect app or extension. It counts apps that say which device they are on and take a refusal: they send a device ID of their own choosing, and an app that sends none is refused where a limit is set. It does not cover what a customer opens in a browser: the subscription page and the file pages (`/openvpn`, `/wireguard`) show the configurations, files and logins to whoever has the link, and a configuration that was copied goes on working without asking the panel. It keeps honest customers to their number; what holds everybody to it is the **user limit** for OpenVPN, L2TP, WireGuard and browsers and the **IP limit** for the V2Ray family. A new device takes the place of one that was not seen for 30 days, and an app that was installed again takes the place of its former self after 48 hours. You can still remove a device by hand at any time. Without a limit the 200 devices seen last are listed.
- Plans carry a speed limit too, copied onto every user created from them.
- **Usage** (the chart icon on a client) draws its traffic over the last 24 hours, 7 or 30 days, or a whole month in the panel's calendar, and splits it per server. **CSV** downloads both. Hours are kept for a month and days for 400 days, in the panel's time zone.
- **Traffic reset** has the shapes NX Panel offers: every hour or day, weekly on a weekday, monthly on a day, yearly on a month and day, or every N days counted from the last reset. Monthly and yearly cycles follow the Gregorian or the Persian calendar; a day the month lacks falls on its last day. A reset clears the used traffic only.
- **Customer details** in the client form keeps Telegram, email, phone, Bale, Soroush Plus and Rubika, which the search box finds and exports carry, plus any field of your own, which is only kept.
- With users ticked, **Adjust** also sets their speed, IP and user limits to one value (empty leaves them), **Download CSV** lists them with their subscription links, and **Download config pack** zips a folder per user with its subscription link, its share links, and the `.ovpn` and WireGuard `.conf` files apps open. **Download CSV of all users** and **Delete expired users…** (expired more than N days ago, 30 by default; not-started and auto-renewing users are kept) are in the ⋯ menu. A reseller exports only its own users, and every export is written to the audit log.

**Who is connected, and why was somebody refused?** Open a client's information (the eye or info button). Beside each limit you see how much of it is in use. **Connections** lists the OpenVPN, L2TP, WireGuard and browser sessions on every server: the inbound, since when, from which address. **Disconnect** ends one; the account stays on, so an app that reconnects by itself may come back. To keep somebody out, switch the client off or change its password. **Refused in the last 24 hours** says why a connection was turned away: the user limit, a wrong password, an expired or used-up account, the device limit or the IP limit. The list is kept in memory and starts empty after a restart of the panel. Resellers see this for their own users.

The speed and IP limits need the `nftables` package, which Ubuntu installs by default. The speed limit does not reach traffic a routing script decides, and Xray traffic that leaves through a WireGuard outbound such as WARP is limited on its way there, through a loopback hop the panel adds.

## Admins, resellers and plans

**Admins** in the sidebar lists everyone who signs in. Each account is on a tier:

- **Main admin** reaches everything, including admins, roles, API tokens, backups and the audit log. One main admin is the **owner**, marked with a crown; only the owner can hand the panel over (**Hand over ownership**).
- **Operator** runs the panel (users, inbounds, nodes, tunnels, settings) but not its administration.
- **Reseller** sees only the users it created, inside an allowance: traffic per cycle, a reset cycle (weekly, monthly or yearly from a day), an account expiry and a user limit. When it runs out its users are switched off until the next cycle or until you raise the allowance; users switched off by hand stay off. **May edit and delete users**, **Sell from plans only** and **Only chosen inbounds** narrow it further, and its profile title, support link and announcement replace the panel's in its customers' apps.

**Roles** makes custom roles. A role is based on a tier and keeps some of its permissions. It also sets:

- **Users it reaches** (operator and admin roles): every user, every user but changes only its own, or only its own. A reseller always reaches only its own.
- Bounds on what its accounts hand out to each user: the smallest and largest quota, the shortest and longest plan, the fewest and most devices. 0 leaves a side open; a largest value also refuses an unlimited user. They hold on create, on an edit that changes one of them, and on a bulk change. Users made before a bound existed stay editable.
- Users per account, for resellers.
- **Sell from plans only** and **Only chosen inbounds**, as on a reseller account. A reseller with lists of its own gets the stricter of the two.
- What happens when an account is switched off or out of allowance: switch its users off while the account is off; keep a reseller's users on when its allowance runs out (by default they go off); lock a reseller's sign-in until it is renewed.

An account can also be given permissions its role leaves out, or lose some it gives (**Permissions for this account** in the account form), always inside its tier. **Switched off** in the account form stops the account from signing in and stops its tokens; the panel owner cannot be switched off.

**Plans** holds the presets users are created from; pick one in the user form and its limits are filled in and applied by the server.

API tokens (**Settings → Security**) act as one account. Pick the account, optionally a lower tier and fewer permissions, the requests per minute (0, the default, is no limit) and how many days the token is valid. **Requests in total** caps the requests a token makes over its life; past it the token is refused, or deleted when **Delete it when used up** is on. The token list shows its use and when it was last used.

**Audit log** records sign-ins always, and every change while **Log admin changes** is on. Every account sets its own password and two-factor authentication from **My account** in the sidebar.

## OpenVPN

An OpenVPN inbound makes the panel run an OpenVPN server on that port. It needs the `openvpn` package on the server, which the installer installs.

**Create the inbound.** On the Inbounds page choose the protocol `openvpn` and a port, then on the protocol tab:

| Field | Meaning |
|---|---|
| Transport | UDP is faster. TCP gets through networks that block or slow down UDP. One inbound serves one of them; create two inbounds to offer both |
| Client subnet | The private IPv4 network connected clients get their addresses from, between /16 and /29. Give every OpenVPN inbound its own |
| DNS servers | Pushed to clients while they are connected |
| Ask for the login | Off: the profile carries the username and password, so the app connects without asking. On: the app asks for them. Turn it on for apps older than OpenVPN 2.6 |

The certificates and keys are created when you save and stay with the inbound. Open the port in the firewall for the transport you chose.

Further fields set what the server and every profile carry:

| Field | Meaning |
|---|---|
| MTU, MSS fix | `tun-mtu` and `mssfix` on the server and in every profile. Empty over UDP gives `tun-mtu 1388` and `mssfix` of the MTU plus 24, at most 1412: packets fit a 1460-byte path, which a GRE, IPIP or SIT relay at its default MTU carries. Over TCP, empty keeps OpenVPN's own. Behind a narrower tunnel, set the MTU to the tunnel's less 72 |
| Data ciphers | Limits the ciphers a client may agree on; empty offers AES-256-GCM, AES-128-GCM and CHACHA20-POLY1305 |
| Split tunnel | Stops sending the default route, so only the VPN subnet goes through the tunnel |
| Control channel key | `tls-crypt` (the default), `tls-auth`, or none, for routers and old apps that support neither key file, such as older MikroTik |

Under **Certificates** the form shows the CA and the server certificate with their names, key type, expiry date and fingerprint, and offers:

- **Download CA**, for apps that import the CA on its own.
- **Issue new keys**: a new CA, server certificate and control channel key, with a key type (ECDSA P-256 or P-384, RSA 2048 or 4096 for routers that know no ECDSA), a lifetime and the two names. The server name is what every profile checks.
- **Use own keys**: paste a CA, a server certificate it signed and the server's private key in PEM.

New keys take effect when the inbound is saved, and every profile handed out before stops working: clients must download their profile again. The same holds after changing the MTU, the ciphers, the split tunnel or the control channel key.

Under **Client profile**, **Extra profile lines** are added to every profile of the inbound, one OpenVPN directive per line, for example `sndbuf 0`. They may only set the connection itself: buffers and MTU, compression, retries and timeouts, routes and DNS (`route`, `route-nopull`, `redirect-gateway`, `dhcp-option`, `block-outside-dns`), `tls-version-min`, `ignore-unknown-option`, `setenv opt` before one of these, and `http-proxy` or `socks-proxy` with a host and a port only. Lines the panel writes itself (`remote`, `proto`, keys, the login), script hooks and anything that names a file are refused. A line that an older version took and this one refuses stays in the inbound, but no profile carries it: the form lists such lines with the reason, and the panel's log names them once at every start. Remove them, or replace them with what the list allows.

**Add clients** on the Clients page as for any other inbound. The client's email is the OpenVPN username and its password is the OpenVPN password, so an email used for OpenVPN may only hold letters, digits and `_ . @ : / = -`.

**Hand over the profile.** A client's information and QR windows show an "OpenVPN profile" block with copy and download; the downloaded `.ovpn` file imports into OpenVPN Connect and other OpenVPN apps. The client's subscription page offers the same file. The subscription URL that proxy apps import does not list OpenVPN, because those apps cannot read it.

**Limits.** Quota, expiry and disabling work as for every protocol and take effect on a connected client within seconds: its session is cut and the app is told access is denied. "User limit" on an OpenVPN client is the number of devices that may be connected at once; a further device is refused. The IP limit does not apply to OpenVPN.

**Coming from 0.2 or 0.3.** On Ubuntu 22.04, Debian 11 and other systems with a systemd older than 252, OpenVPN inbounds did not start under the installed service ("Cannot open TUN/TAP dev" in the log). Updating to 0.4 fixes it; nothing else has to be done.

**Routing.** A rule under Xray Configs → Routing that names the inbound in **Inbound tags** sends its users' TCP and UDP through Xray, so the rule's outbound (WARP, another server, a balancer) carries it, as for a V2Ray inbound; domain rules match through sniffing. An inbound no rule names keeps leaving the server directly. Ping and other non-TCP/UDP traffic always leaves directly, and while Xray is stopped the inbound's traffic leaves directly too.

Not supported yet: IPv6 inside the tunnel and logins by client certificate.

OpenVPN uses one CPU core per inbound. If one is at its limit (`top` shows an `openvpn` process near 100 %), create a second inbound on another port and put some of the clients there.

## WireGuard

A WireGuard inbound is a WireGuard interface of the server itself: the standard kernel WireGuard that `wg-quick` and WGDashboard run. It needs the `wireguard-tools` package, which the installer installs.

**Create the inbound.** On the Inbounds page choose the protocol `wireguard` and a UDP port, then on the protocol tab:

| Field | Meaning |
|---|---|
| Secret Key, Public Key | The server's key pair. Every client config carries the public key, so a new key invalidates the configs already handed out |
| Interface name | The name of the interface and of its file in `/etc/wireguard`. Empty: `mfwg` followed by the inbound's number |
| Subnet, Subnet CIDR | The network new clients get their addresses from. The server takes its first address |
| Server address | Only for a server whose address is not the first of the subnet, or that has more than one, for example `10.0.0.254/24, fd42::1/64` |
| MTU, DNS | The MTU of the interface and of every client config, and the DNS servers written into client configs. An empty MTU is 1280 on both, what the official WireGuard apps use: at 1380 some mobile networks split the 1440-byte packets and lost the second half. Behind a tunnel narrower than 1360, set the tunnel's MTU less 80. A client without a keepalive of its own gets 25 s, so a relay or mobile NAT keeps its UDP mapping; set 0 to send none |
| Hooks | Commands `wg-quick` runs as root before and after the interface goes up or down, one per line; `%i` stands for the interface name |

On a system that confines `wg-quick` with AppArmor, as Ubuntu 26.04 does, a hook can only run what that profile allows: `ip`, `wg`, `nft`, `iptables` and a few basic tools. A hook that runs anything else fails, and the interface with it; `/etc/apparmor.d/local/wg-quick` is where such a system lets you allow more.

The panel writes `/etc/wireguard/<name>.conf`, brings the interface up and gives its clients internet access through NAT. The file belongs to the panel and is rewritten on every change, so change the inbound, not the file. A config in that directory that the panel did not write is never touched; an inbound cannot take its name until you import it.

**Add clients** on the Clients page as for any other inbound. Each gets its own key pair and tunnel address. The client's information and QR windows show the `.conf` and the QR code that the WireGuard apps import.

**Limits.** A client that is disabled, expired or out of quota is taken off the interface within seconds and put back when it is renewed. Usage is read from the interface's own counters. "IP limit" does not apply here. Two devices that use the same key are not told apart, and neither is blocked. "User limit" counts a connected peer with the account's OpenVPN and L2TP connections: while the account is full, its peers are kept off every interface it is not connected on, so another device cannot even complete a handshake, and they come back within two seconds of a connection ending. WireGuard sends no goodbye, so a peer gives its seat back after a minute without traffic, at once when DT Connect says it left, and within about 15 seconds when the same account knocks at another location and the first device no longer answers; configs of a limited account carry `PersistentKeepalive = 25` unless the client sets its own, so an idle device keeps its seat.

**While the panel is stopped its WireGuard interfaces are down**, because nothing would count traffic or enforce a limit. They come back when the panel starts.

### Taking over a server that already runs

Inbounds → General Actions → **Import WireGuard servers** lists the interfaces in `/etc/wireguard` that are not inbounds yet. Importing one turns it into an inbound under the same name. Its port, server key, addresses, hooks and every peer's key and address stay as they are, so the configs your users already have keep working. The interface restarts once, and the previous config is kept beside the new one as `<name>.conf.before-manifold`.

If the server ran WGDashboard, its database is found on its own and adds what the config file does not hold:

- peer names, which become the clients' names
- usage so far
- the clients' private keys, so the panel can show their configs again
- restricted peers, which arrive as disabled clients

Stop WGDashboard before importing (`systemctl disable --now wg-dashboard`); two programs managing one interface undo each other's changes. A WGDashboard that keeps its data in PostgreSQL or MySQL is not read; the import then works from the config file alone.

A client imported without a private key keeps connecting with the config it has, and quota, expiry and disabling apply to it like to any other client. The panel only cannot show that config again.

**Coming from 0.2.** WireGuard inbounds made before 0.3 ran inside Xray. From 0.3 they run on a kernel interface with the same keys and addresses, so their clients need no new config.

Not supported yet: NAT for IPv6 inside the tunnel (IPv6 addresses are carried over; routing them is left to your hooks), and importing the interfaces of a node. Routing rules reach WireGuard inbounds as described for OpenVPN.

## L2TP/IPsec

An L2TP inbound makes the panel run an L2TP server with IPsec in front of it. This is the VPN type that Windows, macOS, iOS and Android have built in, so a customer needs no app: only a server address, a username, a password and one shared key. It needs the `xl2tpd`, `ppp` and strongSwan packages on the server, which the installer installs.

**Create the inbound.** On the Inbounds page choose the protocol `l2tp`. The port is fixed: every L2TP client dials UDP port 1701 and none can be told another. For the same reason a server has one L2TP inbound; to offer more, add a node. On the protocol tab:

| Field | Meaning |
|---|---|
| Require IPsec | On: only sessions encrypted with IPsec are accepted. Off: sessions without encryption are accepted too, for the few devices that cannot do IPsec; devices that can still use it with the same key |
| IPsec key (PSK) | The shared key every device enters once, next to the account's username and password. Leave it empty and the panel generates one. A new key disconnects every device until it is entered there |
| Client subnet | The private IPv4 network connected devices get their addresses from, between /16 and /29 |
| DNS servers | Given to devices while they are connected, two at most |
| MTU | The largest packet inside the tunnel. 1280 fits through every network; raise it only if you know the path |

Open UDP ports 500, 4500 and 1701 in the firewall. A server behind NAT needs all three forwarded to it. Port 1701 can be open to everyone: with "Require IPsec" on, the panel itself drops whatever reaches it without having come through IPsec.

**Add clients** on the Clients page as for any other inbound. The client's email is the L2TP username and its password is the L2TP password, so an email used for L2TP may only hold letters, digits and `_ . @ : / = -`.

**Hand over the account.** There is no file or QR code a device imports. A client's information window shows an "L2TP account" block with the four values to type in, each with a copy button, and the QR window offers the same as text to send. On the device:

- **Windows**: Settings → Network & internet → VPN → Add VPN. VPN type "L2TP/IPsec with pre-shared key".
- **macOS**: System Settings → VPN → Add VPN Configuration → L2TP over IPSec. The key goes in "Shared Secret".
- **iOS**: Settings → General → VPN & Device Management → VPN → Add VPN Configuration → Type L2TP. The key goes in "Secret".
- **Android** up to version 11: Settings → Network → VPN → add, type "L2TP/IPSec PSK". Android 12 and later removed L2TP from the built-in VPN settings; such a device needs another protocol.

If the server itself sits behind NAT, as with cloud providers that map a public address onto a private one, Windows refuses it until the DWORD value `AssumeUDPEncapsulationContextOnSendRule` under `HKLM\SYSTEM\CurrentControlSet\Services\PolicyAgent` is set to 2 on the device and the device is restarted. This is a default of Windows, not a setting of the panel.

**Limits.** Quota, expiry and disabling work as for every protocol and take effect on a connected device within seconds: its session is cut and its next login is refused. "User limit" on an L2TP client is the number of devices that may be connected at once; a further device is refused. The IP limit does not apply to L2TP.

**Several devices behind one address.** Two devices that share one public address, such as two phones on the same home router, may not stay connected to the L2TP server at the same time: IPsec tells sessions apart by address, and theirs is the same. Offer such customers WireGuard or OpenVPN.

**IPsec belongs to the server, not to the panel.** The panel adds one connection, named `manifold-l2tp`, to the server's strongSwan and reloads it. A server that already runs IPsec through the older `ipsec` command is left as it is: the installer adds no second service, and an L2TP inbound that requires IPsec does not start there until strongSwan with `swanctl` is installed by hand.

**While the panel is stopped its L2TP server is down**, as for OpenVPN and WireGuard.

Not supported yet: IPv6 inside the tunnel, logins that use certificates instead of the shared key, and a key per customer (every device of one inbound shares one). Routing rules reach L2TP inbounds as described for OpenVPN.

## What VPN users reach through the server

Users of WireGuard, OpenVPN, L2TP and AmneziaWG in kernel mode leave with the server's own address. They reach the internet with it, and none of what the address opens beside the internet:

- the cloud's metadata service and link-local addresses (`169.254.0.0/16`, `fd00:ec2::254`, and the ones Alibaba and Azure use): always closed
- TCP port 25 on the internet, which gets a server's address onto spam lists: always closed
- private networks (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `100.64.0.0/10`, `fc00::/7`), which are the server's own network, its containers and other users' devices: closed unless **Settings → General → Let VPN Users Reach Private Networks** is on

The rules are a table of their own (`nft list table inet manifold_wg3`), so no accept in the server's firewall, wherever it stands, lets this traffic through. What keeps working: the DNS server the inbound's profile names, on ports 53 and 853 also when it is a private address; the tunnel's own gateway and everything else on the server itself; ports the server publishes, from a container or through a tunnel; and inbounds that a routing rule sends into Xray, where Xray's rules decide.

Turn the switch on where people use the VPN to get to their own home or office network, or to each other's devices. It is for one server: a node has it in its own panel.

## Browser (the DT Connect extension by itself)

A Browser inbound is an HTTPS proxy that web browsers dial by themselves. With it the DT Connect extension for Chrome, Edge, Brave and Firefox is a VPN of its own: the customer signs in there with the subscription link and only the browser goes through the VPN, without the app and without touching the rest of the computer. A browser can dial nothing else on its own, so V2Ray, WireGuard and OpenVPN inbounds do not serve it.

**Create the inbound**, one for each location:

1. Point a domain at the server, or at the relay in front of it, such as `de.example.com`.
2. Get a certificate for that name under **Certificates**. Behind a relay or on a second server use DNS-01, which does not need the name to lead to this server.
3. On the Inbounds page choose the protocol `browser` and a free TCP port. 443 passes the most networks; 8443 or 2053 do as well. Enter the domain and pick the certificate **From the certificate store**. The panel refuses a certificate that is not for the domain.
4. Open the port in the firewall. For a relay, add it to a tunnel's forwards like any other TCP port.
5. Under **Settings → App → Locations** put the inbound in its location. One in no location shows under its own remark.

For an inbound on a node, the certificate's files must be on that node, at the same path: pick the node under the certificate's **Copy to nodes**.

**Who can use it.** With **App access** on, **Browser extension for every user** (Settings → App, on by default) adds every user to the Browser inbounds within half a minute, whatever plan they bought, new users and those that exist. Switch it off to choose the users yourself. The inbound is in no subscription, link or file: only the extension is told of it, with a login of its own for each device.

**Limits.** Each limit of the client holds on its browsers as follows.

- **Traffic, expiry, switching off.** An account is cut as soon as the panel switches it off, and the extension says why: used up, expired or disabled. Renewed, its browser comes back by itself within a minute.
- **User limit.** Each browser holds one seat of the user limit, together with OpenVPN, L2TP and WireGuard, on every inbound and node: with a limit of 2, a phone on WireGuard and one browser fill it, and the next browser is refused; the extension says that the plan is in use on as many devices as it allows, waits up to 40 seconds for a seat to free, and then tries again now and then. One browser holds one seat however many tabs it has open, and moving to another location keeps that seat. Lowering the limit cuts the newest seats at once. A browser that is closed frees its seat within 12 seconds; one whose network vanished, after about 25 seconds, when another device asks for the seat.
- **IP limit, for an account without a user limit.** Browser access goes to every user, so an account of a plan sold by its IP limit alone is held to it on browsers too: its browsers on a server may come from as many public addresses at once as the limit, counted as for V2Ray (an IPv6 /64 is one address; your relays, tunnels and nodes and the IP limit allowlist are not counted). Two browsers at the same address count once. A browser at one address more is refused and told, as above, that the plan is in use on as many devices as it allows; the client's window lists the refusal under the IP limit. Only the browser is refused: unlike V2Ray's, its address is not blocked in the firewall. A lowered limit cuts the browsers at the newest addresses within two seconds. This count is kept on each server, apart from the addresses V2Ray counts. An account that has a user limit is held to that instead.
- **Speed limit.** All browsers of an account on one server share one budget, over every Browser inbound there; see Speed limit above.
- **Device limit.** Signing in takes a slot of the device limit, like the app. Removing a device, signing it out or lowering the device limit ends its browser within about ten seconds, on nodes too when they run this version.
- **Disconnect** in the client's window ends a browser and keeps it out for a minute.

**One login, one browser.** What the extension signs in with only takes a seat; the proxy then gives that browser a secret of its own, which changes every ten minutes. A login copied to a second browser moves the seat there: the first one is cut and says that another browser took its place. The secret passes traffic only from the network the browser is on, one IPv4 and one IPv6 network at once as a dual-stack computer has. When the browser changes networks it is asked for its login there, takes its seat there and gets a new secret, and its connections at the network it left are cut. So a secret copied to another network passes nothing there, and taking the seat with it leaves the browser it was copied from held until its user presses Connect again. Behind your own relays and tunnels the panel cannot tell networks apart, and none of this applies. Another proxy program can still use the client's name and password; it has one seat for each address it connects from, and has to send the login without being asked for it. One account may have 256 connections and 2048 open tunnels on an inbound, far more than its browsers need.

**Extensions before 2.3.** Version 2.3 of the extension is the first to use the secret; older ones pass traffic with what they sign in with, which a copy of it could use as well. So that customers keep browsing until their browser has installed 2.3 from its store, **Allow browser extensions older than 2.3** (Settings → App, on by default) serves them: such a browser passes with its login only while it holds its seat and only from the network it took the seat on, so one login still serves one network at a time, and a browser that changes networks takes its seat there by itself within half a minute. Such a browser offers its login only when asked for it, so the proxy asks whoever reaches it from that network (or, behind your relays and tunnels, from that address) without a login: there someone probing it learns that it is a proxy. A browser that has used a secret once is taken for 2.3 and passes with its login no more. Switch the setting off once your customers have 2.3; it will be removed in 0.31. Each node keeps its own setting.

**What it does not carry.** An HTTPS proxy carries web pages, downloads and video over TCP. UDP does not go through it, so the extension stops a browser's WebRTC from going around it: calls in a web page fall back to TCP or do not connect. The proxy never connects to the server's own addresses, public ones included, nor to private addresses or port 25. So a site on the same server, such as the panel, the subscription page or whatever a shared port serves there, does not open through it; the extension itself reaches the subscription server around the proxy. Someone who opens its address without a login finds an empty web server. Routing rules reach Browser inbounds as described for OpenVPN; the server looks a site's name up itself and hands Xray the address, and rules by domain go on matching from what the browser sends.

**While the panel is stopped the proxy is down**, as for OpenVPN. The extension then holds the browser's traffic back instead of letting it out without the VPN, and connects again by itself.

## Tunnels

A tunnel joins this server to a relay: users connect to the relay, and the relay forwards their ports through the tunnel to this server. Users' configs then name the relay, so this server can be moved, or its IP blocked and changed, without handing anyone a new config.

The two ends have names. The **client** end runs on the panel that serves the accounts, this one. The **server** end runs on the relay, which is best a server running **Manifold Relay** (see [installation](installation.md#manifold-relay)): the installer's second choice, with tunnels and nothing else.

**Protocols.** A new tunnel asks for a protocol first. The list is grouped by what a path lets through, with a line on what each is for:

| Group | Protocols | When |
|---|---|---|
| TCP | tcpmux, tcp, stealth, wsmux, ws | Start with tcpmux. stealth when connections are filtered by their shape |
| Looks like HTTPS | wssmux, wss, native, xhttp, vision | Paths that let little but HTTPS through. The last three carry TCP only |
| UDP | kcp, quic, udp | kcp on paths that lose packets. udp carries UDP ports only |
| Raw packets | pck, pck direct, xdi | Out of reach of limits on normal TCP; xdi travels inside ping. IPv4 only |
| Link with tunnel addresses | AmneziaWG, MASQUE, sni, xdi direct, spoof | An interface on both servers, as before with layer 3. AmneziaWG where UDP gets through |
| Experimental | sudoku, ledger, tide, chameleon | Other shapes, for paths where the rest is filtered |
| Kernel links | GRE, GRETAP, IPIP, SIT, IP6GRE, IP6GRETAP, GRE + FOU, IPIP + GUE, xGRE | Fast, without encryption. The FOU and GUE ones hide GRE and IPIP in UDP |

Not sure? The tunnel test tries them on your path. Give the other server's address and the ports, and save; the rest is under **Fine-tune** and needs no change. For one very fast connection over a far path choose tcp: the mux ones share a server's memory among many users.

BackPack tunnels run the BackPack program by Amin Mohammadi (AminMGMT), shipped unmodified in the package, in two releases: 2.1 for new tunnels and 1.8 for those made before 0.28.0. The kernel links carry no encryption of their own; users' connections stay encrypted end to end. Each end of one needs the other's public IP, and its protocol (GRE is IP protocol 47) must pass the route.

**Create a tunnel** on the Tunnels page with **Add tunnel**. A new tunnel gets a free tunnel subnet from 10.80.0.0/16, a port and a secret. The form says which side opens the tunnel, and which port to open in whose firewall. Under **Forwarded ports**, **relay → client end** lists the ports the relay exposes, typed or pasted as one list: `443`, a range `2053-2096`, another port here `8443:443`, `/udp` or `/both` for UDP, and `esp` for IPsec over a kernel link, apart by commas, spaces or lines. **Add from inbounds** fills the ports of this panel's inbounds by protocol (L2TP adds UDP 500, 4500 and ESP), and **Add a common set** the usual web and CDN ports. Beneath the list the form shows what will be forwarded, and before saving it says when a port is wrong or already taken by an inbound or another tunnel. **Client end → relay** works the other way: this end listens on the port and sends it through the tunnel to a port of the relay, for a service that runs on the relay; those connections reach the relay from this end's tunnel address. Every kind carries both directions; a BackPack reverse tunnel carries the client end's ports through a second tunnel on the tunnel port + 1, opened the same way, whose port must be open too.

**Set up the relay's end**, one of two ways:

1. **Pairing code.** The share button of a tunnel shows a code with the sides already swapped. On the relay's Tunnels page, **Import pairing code** and paste it. Importing a newer code of the same tunnel updates it in place.
2. **Managed relay.** The relay's installer prints its **relay token**, an API token of the **tunnel** scope (make a new one with `manifold relay-token`, or under Panel Settings → Security). Here, under **Relays**, add the relay's panel URL and that token, then choose the relay in the tunnel. This panel then creates, updates and deletes the relay's end itself. A tunnel-scoped token can do nothing on the relay but that. The Relays window asks each relay for its tunnels when it opens and shows whether it answers and which version it runs, marked when it differs from this panel's.

On the relay, `manifold tunnel import CODE` takes a pairing code from the command line, and `manifold tunnel list` shows each end's state measured on the spot.

**HTTPS tunnels** (native, xhttp, vision) run another program beside BackPack: NaiveProxy and sing-box, or Xray. The panel downloads it once and checks it. A relay that this panel manages gets it from here, so it need not reach GitHub. For a server on its own that cannot reach GitHub, the form shows the address of the file: download it elsewhere and upload it in the form.

**Moving to BackPack 2.1.** Tunnels made before 0.28.0 keep running on BackPack 1.8 and can be edited as before. The Tunnels page counts them and shows what each would become. **Move** changes one, **Move all** every one.

- Update the relay first. An older relay is refused with that reason, and nothing changes.
- With a managed relay both ends change at once; users reconnect after a few seconds.
- Without one you get a new pairing code. The tunnel is down until the other server imports it, so have that server's panel open.
- Some protocols of 1.8 have no successor, and the nearest takes their place: the list says which. After a move from L3 pck the tunnel has no addresses of its own any more, and ports arrive at the other server's 127.0.0.1.

**Firewall.** Open the forwarded ports on the relay. The form says which other port to open and on which server: the tunnel port, for the client end's ports the one beside it, for xdi ping, and for xGRE protocol 47. AmneziaWG, MASQUE, kcp, quic, FOU and GUE use UDP on the tunnel port.

**Users' addresses** (kernel links): with **Masquerade on the relay**, every user seems to come from the relay. **Keep each user's address** lets the panel see each user's own IP, which the device limit and the IP log need; the replies are then routed back through the tunnel by a routing table of its own.

**Packet size.** A kernel link without an MTU of its own takes what this server's outgoing interface carries less the outer headers: 1476 for GRE on a 1500-byte interface, 4 less with a GRE key, less again on a cloud interface of 1450. The relay and each VPN inbound fit TCP to the link: every connection through a tunnel, a WireGuard interface or an OpenVPN or L2TP subnet is told to send no more than the narrower of its two routes carries (TCP MSS clamping), so large transfers do not stall on a lost ICMP message. A tunnel narrower than 1460, such as IP6GRE or one the tunnel test lowered, needs the MTU of the VPN inbounds behind it lowered to match (see each inbound's MTU field).

**State.** The Tunnels page and the overview show each tunnel as up, degraded (more than 20 % loss or slow), down, connecting, disabled or error, with latency and loss measured through the tunnel and the traffic it carried. Kernel links stay up when the panel restarts or updates; `manifold uninstall` takes them down.

**Tunnel balancers.** Several tunnels can share ports, for several origins behind one relay or several paths between a relay and this server. On the relay, make the tunnels (kernel links, BackPack layer 3 or BackPack reverse), without forwards of their own, then under **Tunnel balancers** join them and give the ports there. From the panel that manages a relay, the same is done here: make two or more tunnels to that relay, then add a balancer, choose the relay under **Runs on** and pick your tunnels; the panel places the group on the relay, which listens on its ports and spreads them over those tunnels to this server. The relay must run 0.24.0 or later for this, and **Resync** sends the groups again after the tunnels. Three modes. *Failover* uses the first tunnel that answers, in your order. *Balance* spreads new connections evenly. *Weighted* gives each tunnel its share: enter weights, or leave "Measured weights" on and the relay adjusts them slowly from latency, loss and load. Turn on "Keep each client on one tunnel" for L2TP/IPsec. Open a group's row to see, per tunnel and protocol, whether it takes new connections and why not, its connections and traffic, and the last switches. For maintenance choose "Empty it for maintenance" in the tunnel's menu: it takes nothing new; "Cut the rest" moves whoever is left. A tunnel that stops answering is left within about five seconds. A tunnel that comes back waits at least 15 seconds first. **Backups** are tunnels of the group that carry its ports only while none of its members answers, the first that answers in failover, all that answer otherwise; with, say, four members and one backup, the backup takes the traffic only when all four are down, and the ports go back to the members as soon as one answers. When nothing answers at all, the group stays on the tunnels it was on. **Keep each client on one tunnel** (balance and weighted) sends each user's address to the same origin every time instead of taking turns. Users then reach every origin through the same relay address.

**Ports.** The button beside a tunnel's switch opens its ports: traffic and connections of each, "Test the ports", and adding, switching off or removing one. In a list, `443:192.168.10.5:80` sends a port to another machine behind the far end (this opens that machine to everyone who reaches the relay), `10000-10099:20000-20099` moves a range, and `!443` keeps an entry switched off. On kernel links a change touches only the ports that changed; a BackPack tunnel restarts and cuts its users for a few seconds. If a port is taken, the form says by what and offers a free one.

**Updating.** Update the relay as well as the panel: weights, draining, ranges to other ports in a group, ports for other machines and the live view need 0.28.0 there. Until then the panel refuses them with that reason and everything else keeps working. Port ranges, which BackPack tunnels never carried before, work once both run it; nothing has to be saved again. A tunnel in a group cannot be changed to a protocol the group's ports do not go over: take it out of the group first.

**L2TP/IPsec through a relay.** **Add L2TP/IPsec ports** in a tunnel's or a group's forwards adds UDP 500 (IKE), UDP 4500 (IPsec through NAT, which is how a relay always carries it) and ESP, IP protocol 50, which only kernel links carry; add UDP 1701 as well when the L2TP inbound does not require IPsec. Choose **Keep each user's address** under Users' addresses: masqueraded, every user arrives from the relay's address and IPsec keeps one of them at a time. A group needs **Keep each client on one tunnel**, since IKE and the traffic after it must reach the same origin. Windows connects to a server behind a relay only with `AssumeUDPEncapsulationContextOnSendRule` set to 2 (see L2TP/IPsec). A relay that runs an L2TP inbound of its own cannot forward UDP 500 or 4500, which its strongSwan holds, and the relay must run this version or later to take an ESP forward.

### Tunnel test

Before choosing a tunnel, the **Tunnel test** card of the Tunnels page tries them all between two servers and lists them, best first, each with a button that creates it. It works the same on Manifold and on Manifold Relay.

1. On one of the two servers, **Make a test link**. Say whether this server is the panel that serves the accounts or the relay. Check the panel address the other server will reach this one at, and this server's addresses if detection would get them wrong (behind NAT, or with several IPs). The link is valid for 30 minutes and serves one test.
2. On the other server, **Run a test link**: paste it, choose a test and the tunnels to try, and start. Either server can make the link. The one that runs it must reach the other's panel.

| Test | What it does |
|---|---|
| Quick | A short look at every tunnel, the best three measured in two rounds, the two best held |
| Standard | The best five in three rounds, settings tried on two, three held |
| Thorough | The best eight in four rounds with longer phases, settings tried on three, five held |

The window says before the start about how long the test takes and the most data it moves between the two servers for the tunnels chosen. A path that cuts connections can take up to twice as long, because the test then looks for a tunnel that lasts.

While it runs, the page shows the stage, the round, the time left and the data moved. Both servers show the same, and **Cancel** on either stops it on both.

**What the path does.** The report starts with one sentence: the path is clean, loses packets, slows each connection by itself, blocks UDP, carries only small packets, or cuts long connections. Under it stand the kinds of tunnel that suit it. If one of the servers was busy with something else during the test, the page says so; test again when it is quiet.

**The list** has every tunnel, best first. **All services**, **TCP services** (VLESS, VMess, Trojan, OpenVPN over TCP) and **UDP services** (WireGuard, L2TP, OpenVPN over UDP, Hysteria) rank the same results for what you run. "IPv6 users only" marks SIT, which the relay can use only for users who connect to it over IPv6. "Short look" marks a tunnel that was not among the best and was measured once, briefly. **Stability** says whether a long download lasted and how much the speed changed between rounds. Open a row for the rest, and for the settings it won with.

**Did not work** groups the others by reason, with what to do: a kernel module that is missing, a port or protocol the path blocks, a helper program that could not be downloaded.

**Create tunnel** on any row makes that tunnel with the settings it was measured with. Check the name and the ports; on the panel's side they are filled in from its inbounds. Then choose who makes the other end:

- a relay this panel manages, when there is one;
- the other server of the test, when its admin turned on **Let the other server create a tunnel here after the test** when making the link. Turn it on only between servers that are both yours: it is as much trust as a pairing code. It works for one hour after the test, for up to five tunnels, and **Stop allowing** on that server ends it;
- you, by taking the pairing code to the other server.

The window then follows both ends until the tunnel is up, and says which port to open if it does not come up. Tunnels can also be created from an older test in **History**, and from either of the two servers.

Both servers must run the same version of Manifold for a test.

While a test runs it uses 129 ports on both servers, TCP and UDP, from the first one the link names, and ICMP, GRE, IPIP and SIT. The link draws them above 61000 where it can, clear of the ports outgoing connections and new inbounds take; if the other server already uses one of them, make a new link. It opens them in the firewall (also behind ufw) for the other server's address only, and takes everything down when the test ends, is cancelled, or the other server stops answering for 90 seconds. The link's credential reaches nothing on the server but the test, and stops working when the test ends.

## Moving from another panel

**Import** (sidebar) brings users over from another panel:

| Panel | What to give it | Old links |
|---|---|---|
| Marzban | `/var/lib/marzban/db.sqlite3`, or its address and admin login (any database) | `/sub/<token>` and `/sub/<token>/<client>`, checked against its secret |
| PasarGuard | `/var/lib/pasarguard/db.sqlite3`, or its address and admin login | the same as Marzban |
| Marzneshin | `/var/lib/marzneshin/db.sqlite3` | `/sub/<username>/<key>` |
| 3x-ui, x-ui | `/etc/x-ui/x-ui.db` | `/sub/<subId>` (the sub id is kept) |
| s-ui | `/usr/local/s-ui/db/s-ui.db` | `/sub/<name>` |
| Hiddify | the JSON backup (Settings → Backup) | the user's UUID as the sub id |
| Remnawave | its address and an API token | the short UUID as the sub id |

The preview shows how many users there are, which protocols they have and who is already on this panel (those are skipped). Then pick, for each protocol, the inbounds its users go to; a user keeps its UUID (VLESS/VMess) or password (Trojan, Shadowsocks, Hysteria 2), quota, usage, expiry, note and reset cycle. Users with none of the picked protocols can go to fallback inbounds with new credentials.

To keep old links working, leave **Keep the old subscription links working** on, point the old subscription domain at this server and give the subscription server the old path. For a Marzban or PasarGuard read over the API, paste the old panel's subscription secret (`SELECT secret_key FROM jwt;`) so links it handed out at any time are recognised; without it only each user's current link is. A token from before the old panel revoked a user's links stays refused.

## Moving to another server

A **full backup** (Overview → Backup → Full backup for a move) holds everything the move needs in one `.tar.gz`: the database with every client, inbound and tunnel, the certificates and keys the settings and inbounds point at, and this server's public address.

On the new server, install Manifold, then **Restore a full backup**. Before changing anything, the panel shows what the move does:

- For every address users' configs carry, whether it still leads to the new server. A **domain** keeps working once its A record points at the new IP; the check says whether it already does. An address of a **relay** keeps working as it is. The old server's **bare IP** stops working unless that IP is moved to the new server: those users need new configs, or keep the IP.
- For every tunnel, what its other end needs: a managed relay is sent the new address automatically after the restore; a tunnel paired by code needs its new pairing code imported on the relay; a BackPack tunnel that this server dials needs nothing.
- Ports held by another program, missing programs (openvpn, wireguard-tools, xl2tpd) and a backup from a newer panel, any of which stops the restore until fixed.

The restore keeps this server's panel port, path and certificate unless told otherwise, so the panel stays where you reach it; after it, sign in with the old server's login. Inbounds that listened on an address the new server lacks listen on every address. Optionally the old IP is replaced by the new one wherever the panel stores it (hosts, external proxies, share addresses, subscription URL); users then need their configs again.

Every account keeps its keys, UUIDs, passwords and certificates, so **what decides whether a user's config keeps working is only the address in it**. Point users at a domain or a relay, and a move costs them nothing.

## Subscriptions

**Settings → Subscription → Subscription domains** lists the hosts links are built on, one per line. New links use the first; every host on the list keeps answering, so a domain that gets blocked is replaced by putting a new one on top while users' apps refresh onto it. `*.sub.example.com` gives every user a host of its own, such as `k4m2xr8qv.sub.example.com`, so one blocked name costs one customer; it needs a wildcard DNS record and a wildcard certificate. A reseller's **Subscription domain** (its account form) puts its customers' links on its own domain. Behind a CDN, a subscription URI such as `https://*.cdn.example.com/sub/` names each user the same way.

**What an app gets.** The subscription link gives an app the V2Ray family (VLESS, VMess, Trojan, Shadowsocks, Hysteria, TUIC) and nothing else, on every system. For WireGuard and OpenVPN the customer opens the same link in a browser, or uses the file pages below. A customer whose plan has only those sees one entry in a proxy app that says to open the link in a browser; its text is **Entry for plans without proxies** under Settings → Subscription → Information. If an app of your customers does handle WireGuard entries, name it in **Apps that also get WireGuard**, for example `(?i)nekobox`, and restart the panel.

**sing-box profile** (Settings → Subscription, on by default at `/singbox/`) serves the same entries as a full sing-box profile for SFA, SFI, Hiddify and Karing: a `proxy` selector, an `auto` URL test, and WireGuard as an endpoint for the apps you named for it. **Base profile** takes a profile of your own whose DNS, inbounds and route are kept as written. With **Serve sing-box apps on the main link** on, those apps get the profile from the ordinary link. The QR window shows the sing-box link on its own tab.

**Page theme** decides what a user sees when the subscription link is opened in a browser. **Aurora** (dark) and **Paper** (light) are built in; **Catalogue** lists more themes from the Manifold repository, installed with one click and updated when a newer version appears. Where GitHub is blocked, **Catalogue address** can point at a mirror of `sub-themes/catalog.json`. Every theme shows usage, expiry, the subscription QR code, buttons that add the subscription to Happ, v2rayNG, Hiddify, Streisand, sing-box and Clash, and each configuration with its own QR code, in English, Persian (right to left), Russian or Chinese, from `?lang=` or the browser. **Custom theme folder** still takes a folder of your own and overrides the picked theme; writing one is described in `sub-themes/README.md`.

**File pages.** Customers who use OpenVPN Connect or the WireGuard app instead of a VPN app get every location's file from two pages under their own subscription link: `<subscription link>/openvpn` and `<subscription link>/wireguard`, such as `https://sub.example.com:2096/sub/k4m2xr8qv/openvpn`. Each page lists one block per app location, in the locations' order and with the country's flag, then the inbounds that serve no location under their remark, each with a download button. The OpenVPN page shows the login once at the top with copy buttons; the WireGuard page adds each config's QR code for the phone app and a **Download all (ZIP)** button, which the WireGuard apps import in one go. Files are named after their location (`Germany.ovpn`, `Germany-2.ovpn` for a second server there, `Netherlands.conf`) and can be fetched directly: `/openvpn/<n>`, `/wireguard/<n>` (n counts from 1 in page order) and `/wireguard/all.zip`. The pages are in Persian, right to left, by default and in English for a browser that asks for it or with `?lang=en`; they answer exactly when the subscription link does.

The subscription server is on by default and listens on its own port (2096). Its address, path and the extra formats (JSON and Clash, both off by default) are set under Panel Settings. Open that port in the firewall before handing out subscription links.

## App

**Settings → App** lets customers sign in to a VPN app with their subscription link and their username. **App access** is off until it is switched on and saved. The app asks the subscription server, so the subscription server must be on and reachable; it answers on every subscription path, so whichever link the customer has works.

- The username is the client's name (email) in the panel, in any letter case. It is what a leaked link alone does not give: five wrong usernames from one address on one link block that address for 15 minutes. The link itself still works in other apps, as before.
- A device signed in to the app takes a slot of the client's **device limit** (HWID), the same limit the link's other apps share, so a customer on iOS who uses Streisand or Happ and a customer on Windows who uses the app are counted alike. App devices appear in the client's device list with their name and system; removing one there signs it out of the app. Changing the subscription link or the client's name signs out every device.
- The app shows the account's usage, expiry and devices, and every configuration of the subscription by server: Xray protocols (VLESS, VMess, Trojan, Shadowsocks, Hysteria 2, WireGuard) come with the Xray outbound to run, OpenVPN with its profile and L2TP with its account.
- **Locations** are the places the app offers, such as Germany: a name, a two-letter country code for the flag, a city and a timezone, which the app can give the device while it is connected. Link to a location every inbound that serves that place, on any protocol and any server; an inbound serves one location at most. **What serves where** lists every inbound with its location, and a location chosen there moves the inbound. An inbound in no location is still used by the app's quick connect. An upgrade turns each server that had a location into a location holding that server's inbounds.
- **Browser extension for every user** lets the DT Connect extension work without the app; see [Browser](#browser-the-dt-connect-extension-by-itself). It does nothing until there is a Browser inbound.
- **Allow browser extensions older than 2.3** keeps extensions that do not yet use the proxy's secret working, at their seat's network alone; see [Browser](#browser-the-dt-connect-extension-by-itself). Switch it off once your customers have extension 2.3.

**Settings → App notices** publishes news, changes and important announcements to every signed-in app. Write the text (in Persian: the app always shows it right to left, in a Persian font, whatever language the customer uses), pick a level and press **Publish**:

- **Info** goes to the app's bell only.
- **Warning** also shows an amber banner at the top of the app, and **Critical** a red one, until the customer closes it with its ✕. A notice that arrives while the app sits in the tray also comes as a system notification.

The app fetches its profile every 10 minutes and whenever the customer presses its refresh button, so a notice, a new location or a changed config reaches it within that time. **Delete** removes a notice; apps drop it on their next refresh. The app receives the 50 newest notices.

The app always receives OpenVPN profiles with the login in them, even when the inbound's **Ask for the login** option leaves it out for other apps: the customer signed in to the app and never types an OpenVPN password.

**Settings → App reports** shows what customers send with **Report a problem** in the app (DT Connect 1.1 and later): their message and the app's log since it started, with the device, the app version, the account's username and its Telegram ID, so you know whose it is. The app takes passwords, keys and links out of the log before sending it. A report not opened yet is marked **New**, and the menu item counts them. Open one to read the log, copy it or download it as a text file. The search box finds the reports of one user by username, Telegram ID or text, and a user's own reports also show at the bottom of that user's information window on the Users page. Each device can send 5 reports an hour and each subscription 10; the panel keeps the newest 500, with at most 200 MB of logs.

The API the app uses is under Subscription Server in the API documentation (`app/v1/login`, `profile`, `logout`, `report`).

## Several servers

Install Manifold on each additional server, create an API token there, and add the server on the Nodes page of the main panel. The main panel then sends inbounds and clients to the node and collects its traffic figures, so one account and one quota cover every server.

**Install over SSH** (Nodes page) does both steps for you. Give the server's address, the port its panel should listen on, and an SSH user (root, or one with passwordless sudo) with a password or private key. **Read host key** shows the server's SSH fingerprint before anything is sent; compare it with `ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub` on the server and accept it. The panel then logs in, runs the installer, gives the node a self-signed certificate and pins it from the installer's own output, mints a node-admin token, and adds the node. The log streams in the window. The password or key is used for that install only and never stored; the server needs to reach GitHub to download the installer.

Update each node with `manifold update` on that node, or with **Update over SSH** in the node's menu, which runs the same updater over SSH. The update action on the Nodes page is refused by every node: a panel never downloads or runs an updater itself.

**User limit across servers.** Every two seconds the main panel asks each node which OpenVPN, L2TP, WireGuard and browser connections it holds and tells it how many each account holds elsewhere, so a single-user account connected in one location is refused in every other. When two devices get in on two servers in the same instant, the newer is cut. A node that has not heard from the main panel for 30 seconds counts its own connections only. Each node must run this version or later; an older node's connections are not counted.

**Reach through a proxy** (node form) connects the panel to the node through an http, https or socks5 proxy, such as `socks5://127.0.0.1:1080`, instead of directly. It replaces **Connection outbound**, which goes through one of the panel's own Xray outbounds.

**Clone** in an inbound's menu with **Keep the copies in step** on puts a copy of the inbound on each node you pick, with the same port, settings and users. From then on an edit to any copy reaches all of them, and a user put on or taken off one copy is put on or taken off all, as long as the account may use that copy. Each copy keeps its own traffic, its own switch and its node's address. The Node column marks linked copies; **Unlink from its copies** lets one copy go its own way.

**Traffic multiplier** (node form) counts users' traffic on that node against their quota times the factor: 2 for an expensive route, 0.5 for a cheap one. Usage history keeps the real bytes. **Periodic usage limit** caps the node's own traffic per week, month or year, in either calendar: at the limit the panel switches the node's inbounds off and the list says **Stopped by usage limit**; when the next period starts, or the limit is raised, exactly those inbounds are switched on again. An inbound you had switched off yourself stays off.

**Stats** on a node shows its health over an hour to a whole month: an availability bar (green answered, red not reporting, grey not watched while the panel was off), uptime counted only over watched time, CPU and memory, and each user's traffic through that node, with CSV. Samples are taken every five minutes and kept 90 days. **Logs** reads the node panel's own log at the level you choose.

## Shared ports

**Shared ports** (sidebar) lets one TCP port, usually 443, serve many things. Each connection is handed, untouched, to the target that its TLS server name (SNI) or HTTP `Host` names, so a REALITY inbound, a TLS inbound, the panel and the subscription server can all answer on 443.

1. Move each service to a free local port: an inbound to `127.0.0.1:8443`, the panel to its own port as it is.
2. Add a shared port on 443 with one route per service: its host names (for REALITY, the server name it imitates; `*.example.com` covers one label under the domain) and its target, such as `127.0.0.1:8443`.
3. Optionally send everything else to a web site, or leave it closed.

Routes are tried from the top; a route can also require an ALPN such as `h2`. A target sees the shared port as its client unless the route sends a PROXY header; then turn on **acceptProxyProtocol** in that inbound's transport so the device limit and the IP log see the real address. A shared port cannot take a port a local TCP inbound, the panel or the subscription server holds, and an inbound cannot take a shared port's. Shared ports run on this server only.

## Command line

The `manifold` command manages the service and the panel settings, and works while the panel's pages are down. On its own it opens a menu ([Installation](installation.md#managing-the-service)); `manifold help` lists the commands.

| Command | Effect |
|---|---|
| `manifold settings` | Print the port, the URL path and whether the login is still a default one |
| `manifold login [NAME PASS]` | Set the login; random when omitted, printed once. The menu asks for a password of your own without putting it on a command line, which every user of the server can read |
| `manifold port N` | Set the panel port |
| `manifold setting -subPort N` | Set the subscription server's port |
| `manifold path /p/` | Set the URL path the panel is served under |
| `manifold setting -listenIP IP` | Bind the panel to one address |
| `manifold setting -resetTwoFactor` | Turn two-factor login off, for a lost device |
| `manifold cert issue -domain NAME` | Get a Let's Encrypt certificate over HTTP-01 for a domain or the server's IP, serve the panel with it and keep it renewed. `-dns cloudflare` or `-dns arvancloud` with `MANIFOLD_DNS_TOKEN` proves it over DNS instead |
| `manifold cert -webCert FILE -webCertKey FILE` | Set the panel's certificate and key; `manifold cert -reset` goes back to plain HTTP |
| `manifold doctor` | Check what keeps the panel from being reached, and what slows a busy server down: a full connection table, a kernel that is not tuned, L2TP without the kernel's help |
| `manifold tune [on\|off\|status]` | Set the kernel's network up for many users: larger buffers and queues, BBR, a larger connection table. It only raises values, a setting of your own in `/etc/sysctl.d` wins, and `off` puts everything back |
| `manifold backup create [-out DIR] [-passphrase P]` | Write a full backup; `manifold backup restore -in FILE` puts one back with the panel stopped |
| `manifold setting -getApiToken` | Print a fresh API token and invalidate the previous one. `-tokenName` and `-tokenScope` (`admin`, `monitor`, `node-sync`, `node-admin`, `tunnel`) choose which |
| `manifold db` | Which database the panel runs on, whether its PostgreSQL server answers, and the client tools ([SQLite or PostgreSQL](installation.md#sqlite-or-postgresql)) |
| `manifold db postgres [DSN]` | Move the panel onto PostgreSQL: one installed here, or the server DSN names |
| `manifold db sqlite` | Move the panel back onto SQLite |
| `manifold db client [MAJOR]` | Install the PostgreSQL client tools the panel's backups and restores use |
| `manifold migrate-db --dsn DSN` | Copy the SQLite database into PostgreSQL, without switching the panel |
| `manifold migrate-db --to-sqlite FILE` | Copy the panel's PostgreSQL database into a new SQLite file, without switching the panel |
| `manifold migrate-db --dump FILE` | Write the SQLite database as a portable text dump |

`login`, `port`, `path` and `cert` restart the panel themselves. After `manifold setting ...`, run `manifold restart`.

## API

Everything the interface does goes through the HTTP API. The API Docs page lists every endpoint, and the OpenAPI description is served at `/panel/api/openapi.json`. Requests authenticate with a bearer token; give each integration its own token with the narrowest scope that works.

For a sales bot, `GET /panel/api/clients/subEntries/:subId` returns the same links as `subLinks/:subId`, in the same order, each with the inbound it comes from and that inbound's app location: `{"link", "inboundId", "protocol", "locationId", "location", "countryCode", "city", "sortOrder"}`. `locationId` is 0 for an inbound in no location and `inboundId` 0 for a client's external link. A bot can then send one location's OpenVPN or WireGuard file and point to the file pages above for the rest.

`GET /panel/api/server/speeds` answers the same numbers in bytes per second. Add `?email=<client>` for one user, repeated for several. The first call after a quiet time takes about three seconds. A token of the `monitor` scope gets the inbounds and the total, without users.

## Certificates

**Certificates** (sidebar) gets certificates from Let's Encrypt and renews them in the last third of their life (30 days before a 90-day one expires). Give the domains and how to prove them:

- **DNS-01**: the panel writes a TXT record through Cloudflare (an API token with Zone → DNS → Edit) or ArvanCloud (an API key). The only way to get a wildcard (`*.example.com`, which does not cover `example.com` itself; add both). Works behind a CDN and needs no free port.
- **HTTP-01**: the domain points at this server and port 80 is free while the order runs. The server's IP address works too: Let's Encrypt gives it a six-day certificate, which the panel renews about two days before it ends.
- **TLS-ALPN-01**: the same on port 443, so only when Xray is not on 443.

Each certificate is kept as `/etc/manifold/certs/<name>/fullchain.pem` and `privkey.pem`. In an inbound's TLS settings, **From the certificate store** fills both paths; for the panel's own HTTPS, put the same paths under Settings. After a renewal Xray restarts if an inbound reads the files, and the panel serves the new certificate within a minute without a restart. Pick nodes under **Copy to nodes** and every renewal is copied to the same path on them. **Upload** keeps a certificate you got elsewhere (the chain and its key, checked to belong together); it is not renewed. The **Test CA** switch uses Let's Encrypt staging, which has no rate limits but is not trusted by browsers.

Webhooks get `cert.issued`, `cert.failed`, and `cert.expiring` (once a day, from two weeks ahead, or the last sixth of a short certificate's life, for one that will not renew by itself).

## Webhooks

**Webhooks** (sidebar) sends events out as they happen. A webhook is your own URL, an [ntfy](https://ntfy.sh) topic (push notifications on a phone) or a Bale chat (a bot token and the chat id; the bot must be in the chat). Pick the events it hears, or none for all of them. **Send a test** queues a `webhook.test` event; the history button shows every delivery with what was sent and what came back, and sends one again.

Events: `user.created`, `user.updated`, `user.deleted`, `users.bulk_changed`, `user.enabled`, `user.disabled`, `user.expired`, `user.expiring` (a day before), `user.limited`, `user.quota_warning` (80% used), `user.first_connected`, `user.traffic_reset`, `node.up`, `node.down`, `node.usage_stopped`, `node.usage_resumed`, `outbound.up`, `outbound.down`, `xray.crash`, `cpu.high`, `memory.high`, `login.attempt`, `backup.succeeded`, `backup.failed`.

An HTTP webhook receives a POST with JSON `{"id", "type", "time", "source", "data"}`; for user events `data` holds the email, sub id, owner, traffic, quota and expiry. Check the signature before trusting it:

```python
import hmac, hashlib
expected = "sha256=" + hmac.new(secret.encode(), (timestamp + ".").encode() + body, hashlib.sha256).hexdigest()
ok = hmac.compare_digest(expected, request.headers["X-Manifold-Signature"])
```

`timestamp` is the `X-Manifold-Timestamp` header; reject old ones. `X-Manifold-Delivery` is the event id, the same on every retry. A new HTTP webhook gets a secret if you leave it empty, shown once. Without a 2xx answer a delivery is retried after 30 seconds, then up to 8 hours apart, about a day in all.

A reseller sees only its own webhooks, hears only about its own users, and can only send to public addresses.

## Addons

**Addons** (sidebar) installs programs that run next to the panel, such as a sales bot, from their manifest (`addon.json`):

```json
{
  "id": "my-bot",
  "name": "My bot",
  "version": "1.0.0",
  "permissions": ["users:read", "users:write"],
  "events": ["user.created", "user.limited", "user.expired"],
  "webhook": "https://bot.example.com/manifold",
  "panelUrl": "https://bot.example.com/admin"
}
```

Installing gives the addon an API token that acts as your account, limited to the permissions it lists and never more than you have, and a signed webhook for the events it lists (see Webhooks for the signature). Both are shown once; put them into the addon's settings. Installing the same id again updates its permissions and events and keeps the token. The switch turns the token and the webhook off together; uninstalling removes them, after which the addon can do nothing on the panel.

## Live traffic

**Live traffic** (sidebar, under Network) lists every inbound with what it passes right now, down and up, its share of the total and a line of the last two minutes; idle inbounds stay in the list. Filter by protocol or by server. Beside it are the fastest users. The overview shows the five busiest inbounds, the inbounds page a total and a sortable column, and the users page a speed for each user; choose **Fastest right now** in its sort list to find who fills the line.

The numbers are measured every two seconds, and only while such a page is open, so the first one appears after about three seconds. They cover every protocol and every node. An average over four seconds is shown, so a speed test in the app may jump more than the panel does. A dash means that the panel has no fresh number, for example while the connection to it is lost.

A node on an older version shows its inbounds' speeds, up to 20 seconds late, and none for its users; update it for both.

## Monitoring

The overview opens with the business side: active users, who is online, who expires within a day, who is out of traffic, today's traffic and how many nodes answer. A failing backup target or webhook deliveries given up show as a warning under the tiles.

If an inbound of WireGuard, OpenVPN, L2TP or Browser cannot start, the Inbounds page says which one and why, and when the panel tries again. Typical reasons are a port another program holds, a missing package and a certificate that cannot be read. The panel keeps trying, at growing intervals of up to a minute.

For Prometheus, create an API token (Settings → API tokens) with `stats:read` and scrape `/panel/api/metrics` with it:

```yaml
scrape_configs:
  - job_name: manifold
    scheme: https
    metrics_path: /<web base path>/panel/api/metrics
    authorization:
      credentials: <token>
    static_configs:
      - targets: ["panel.example.com:2053"]
```

It carries this server (CPU, memory, disk, load, network, connections), Xray, users by state, users online, today's traffic, each inbound's traffic, each node (up, latency, CPU, memory), webhook deliveries waiting or given up, and each backup target's last run. `?users=1` adds a series per user; leave it off on a panel with many users.

`manifold/grafana/manifold.json` in this repository is a Grafana dashboard for it: Dashboards → New → Import, pick the Prometheus data source.

## Backup

**Backups** (sidebar) makes full backups on a schedule. A target is this server (`/etc/manifold/backups` by default), an S3-compatible bucket (AWS, Cloudflare R2, ArvanCloud, MinIO; give the endpoint without the bucket) or another server over SSH or SFTP (read and accept its host key first). Each target has its own interval in hours (0 for by hand only) and how many of the newest backups to keep; older ones there are deleted, and files the panel did not write are never touched. **Run now** backs up at once, and the folder button lists what the target holds.

With a **passphrase** every backup to that target is sealed with AES-256-GCM and named `….tar.gz.enc`. Restoring one under Overview → Backup asks for it. Without the passphrase nobody can restore it, so keep it somewhere other than the server. From the command line, with the panel stopped:

```bash
manifold backup decrypt -in backup.tar.gz.enc -out backup.tar.gz -passphrase '…'
systemctl stop manifold
manifold backup restore -in backup.tar.gz.enc -passphrase '…'
systemctl start manifold
```

`MANIFOLD_BACKUP_PASSPHRASE` can carry the passphrase instead of `-passphrase`.

**When a backup or the database gets into other hands,** it opens more than this server: it holds the API token of every node and relay, the key the panel shows its nodes, every customer's login and the panel's own secrets. Give each node a new API token (on the node: Settings → Security, then delete the old one) and each relay a new relay token (`manifold relay-token` there), enter them here, and change the panel's login and API tokens. A passphrase on the backup targets keeps a copied backup shut.

For a move to another server, use the full backup described above. It leaves out what was uploaded to the connection guide (`/etc/manifold/sub-guide/`): videos can be far larger than a backup a bot or a bucket takes. Copy that folder to the same place on the new server, or upload the files again; until then the guide's videos and pictures do not load. Everything the panel knows is in `/etc/manifold/`. For a consistent copy, either stop the panel first or write a dump:

```bash
manifold migrate-db --dump /etc/manifold/backup.dump
```

Keep copies off the server.
