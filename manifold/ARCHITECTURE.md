# Manifold — Architecture and Roadmap

Version 0.29 · 2026-12-24 · Status: P0, OpenVPN, WireGuard, L2TP/IPsec, tunnels, full backups, the access model, limits and usage, subscriptions, nodes, shared ports, scheduled backups, webhooks, monitoring, the certificate store, importers, tunnel groups, the addon groundwork, the 3x-ui style installer and management menu, Manifold Relay, the app API, the tunnel test and browser inbounds delivered; see 8.1 to 8.28 for what they leave open

Decision log:

- 2026-12-24 — A browser alone gets an inbound of its own (`browser`), an HTTPS proxy. An extension can point the browser at a proxy and at nothing else: it opens no sockets, so WireGuard, OpenVPN and the V2Ray protocols are out of its reach. Of the proxies a browser dials, only HTTPS hides what passes and carries a login

- 2026-12-24 — The proxy is Go code in the panel (`internal/browserproxy`), not Xray. Xray's `http` inbound speaks HTTP/1.1, where a browser opens at most 32 connections to a proxy and a page with many slow requests stalls; it takes no user without a restart; and its MASQUE inbound is CONNECT-IP, which no browser speaks. The panel's proxy speaks HTTP/2, so all tabs share one connection

- 2026-12-24 — A device's proxy login is made from the account's password and the device with HMAC, and is given only in the app profile. It is not the account's password, since an extension's storage is easier to read than an app's, and two devices of an account can be told apart, which the user limit needs. Nothing new is stored: a new password ends every device's login

- 2026-12-24 — The extension asks the proxy for a seat before it sends the browser there (`POST /.well-known/browser-proxy` on the proxy itself). A proxy can only answer a page with 403 or 407, which a browser shows as an error page or a login window; asked beforehand, it says "used up" or "connected elsewhere" in words

- 2026-12-24 — Every user gets the Browser inbounds by itself while app access is on (`appBrowser`, on by default), whatever plan they hold. The owner's customers hold V2Ray, WireGuard or OpenVPN plans, and none of those carries over to a browser: an inbound to be attached by hand would have left the extension empty for all of them

- 2026-12-24 — The proxy reaches nothing on the server or in a private network, and not port 25. It dials from the server itself, so without that rule a customer's browser would reach the panel, a cloud provider's metadata address and every service that trusts the machine it runs on. The address is checked after the name is resolved, on the very address that is dialled

- 2026-12-24 — BackPack 2.1.0 is shipped beside 1.8.5, not in its place. The two do not speak to each other on any transport, so replacing the program would have cut every tunnel whose two servers are not updated in the same minute. Each end names its release (`engine`, 0 for 1.8.5 and 2 for 2.1); a row without one runs exactly the file it ran before, held to files made with the old code (`testdata/backpack-v1.txt`). 1.8.5 leaves the package once no tunnel needs it

- 2026-12-24 — A tunnel is moved to 2.1 by its admin, never by an update. The panel says first what each would become. 2.1 has no reverse tunnel the relay dials and no `udp` or `quic` layer-3 carrier, and its `pck` carries ports only, so those get the nearest kind the same side dials over the same IP protocol: relay-dialled streams → direct `pck`, L3 `udp` → AmneziaWG, L3 `quic` → MASQUE when the client end dials and AmneziaWG otherwise, L3 `pck` dialled by the client end → reverse `pck`. With a managed relay the relay's end goes first and this server's follows only when the relay took it; without one the other server needs a new pairing code

- 2026-12-24 — An older relay is recognised by the page it does not have (`GET /tunnels/engines` answers 404), not by its version: two builds of one version can differ. A 2.1 tunnel for such a relay is refused before anything is saved. Pairing codes of 2.1 ends are version 3, which older panels refuse

- 2026-12-24 — Certificates, UUIDs, x25519 and AmneziaWG keys, paths and names of the new transports are derived from the tunnel's secret with HKDF-SHA256, so both ends compute the same ones, nothing new is stored or sent, and a pairing code stays as long as it was. Their public halves are shown to whoever connects, so a 2.1 tunnel's secret has at least 32 characters; a shorter one is replaced when a tunnel is moved. Only the side that needs a private key writes it, in files of mode 0600

- 2026-12-24 — Xray, sing-box and NaiveProxy, which BackPack starts beside itself for `native`, `xhttp` and `vision`, are fetched by the panel and not by BackPack: BackPack's own folder is under `/usr`, which the unit makes read-only, and a relay in Iran often cannot reach GitHub. They live in `bin/helpers`, pinned to the releases BackPack 2.1 is made for and checked by SHA-256 whoever brings them: the panel's own download, the panel that manages the relay (every 30 s it looks for a relay that lacks one), an upload in the tunnel's form, or a file put in the folder. They are not in the package: three programs of 21, 32 and 4 MB that most servers never run

- 2026-12-24 — The new direct carriers are carriers of the layer-3 kind and not kinds of their own: forwards, addresses, probes, groups and conflicts stay one code path. `pck` of 2.1 is the exception, without an interface; `Tunnel.MapsPorts()` puts it with the reverse tunnels

- 2026-12-24 — BackPack's own GRE, IPIP and SIT are not offered: the panel makes those itself, and they outlive a restart of the panel. FOU, GUE and xGRE are, since the panel has nothing like them

- 2026-12-24 — A reverse tunnel of 2.1 has no way back for the client end's ports, and 2.1 has no `[direct]` engine to carry them as 1.8.5 did. They go through a second tunnel on the port beside the tunnel's, `pck` dialled by the same side. That needs IPv4 between the servers, which is checked at the save

- 2026-12-24 — A new tunnel starts as `tcpmux` of 2.1, dialled by the client end: one open TCP port on the relay is all it needs, it carries TCP and UDP and can join a group. It used to be L3 over `udp`, which 2.1 does not have. This is also what BackPack's own advice gives for a clean path

- 2026-12-24 — The form asks for the protocol, an address, the port and the forwards. All else is in "Fine-tune", closed, with each option only where the engine takes it. The form's table of protocols (`protocols.ts`) and the engine's are both held to `testdata/protocols-v2.json`

- 2026-12-24 — `spoof` is offered in the form and left out of the tunnel test: it works only where no provider on the way drops forged sources, and testing that means sending them

- 2026-12-24 — The panel holds BackPack 2's lock for a 1.8.5 process that captures packets (`pck`, `sni`). 2.1 starts no such tunnel on a server where another BackPack captures packets without its lock, so one old `pck` tunnel kept every new one down

- 2026-12-24 — Only BackPack 2's AmneziaWG gets a soft memory limit (`GOMEMLIMIT`), an eighth of the server's memory, 64 to 256 MB. Its queue grew to 700 MB in a test and is mostly garbage. The buffers of a muxed transport are in use: over a limit Go collects without end, more than a core of it

- 2026-12-24 — Muxed transports of BackPack 2.1 leave Setup's numbers where a crowd on slow lines needs it. `tcpmux`, `wsmux`, `wssmux`, `sudoku`, `ledger`, `tide` and `chameleon` run on mux version 2 and not 1, whose one 4 MiB buffer a session's users share: a thousand slow users took 565 to 709 MB, and 20 stalled phones cut off 44 of 60 others. What an end holds for one user is a 4000th of its server's memory in steps of 64 KiB, at least 128 KiB and at most the preset's (2 MiB for these seven): 256 KiB with 1 GiB. The price is the speed of a single connection, 17 Mbit/s at 100 ms there against 188 on Setup's numbers and 5 on 1.8.5; eight together reach 129

- 2026-12-24 — A KCP session of `kcp`, `pck` or `xdi` takes 256 connections and not Setup's 8, and the client end's session buffer is 4 MiB. BackPack's client end opens no more sessions than 128 MiB of these buffers make, so Setup's numbers held a tunnel to 64 connections, and 300 users got a fifth of what 1.8.5 brought them

- 2026-12-24 — A move to 2.1 whose answer from the relay is lost sends the relay its old end back, twice if need be. Only an answered refusal, or a request that never left, proves that nothing changed. When the old end is not confirmed either, the panel says the relay's state is unknown and leaves that relay's other tunnels alone

- 2026-12-24 — The move dialog warns of direct `pck` (`sharedBuffers`): all its users share two sessions of 8 MiB, BackPack has no setting for them, and 40 stalled phones stopped everyone, where 1.8.5's relay-dialled `tcp` went on

- 2026-12-24 — The service loads the kernel module `fou` before it starts (`ExecStartPre=-+/sbin/modprobe -q fou`). The unit may not load modules and nothing loads this one by itself. Nothing is written to `/etc/modules-load.d`, so there is nothing to remove with the panel

- 2026-12-24 — Every row of a tunnel test is on one scale. Finalists were ranked against finalists and the rest kept the score of their short look, so a tunnel measured for one second could stand above one measured for thirty. A short look is now brought to the scale of the full rounds by what the finalists gained between the two (the median ratio), is marked as estimated, and can never stand above the best row measured in full: a row that would is measured in full first

- 2026-12-24 — Finalists are measured in turn, A B C and again A B C, two to four rounds. A path that changes by the minute then changes for all of them. Rates and latencies are the median of the rounds, losses the mean, so that one bad moment decides nothing and no loss is hidden. How far a tunnel's rate moved between rounds is shown and costs it points. Two rows less than two points apart are called equal and share a score: two runs of one tunnel differ by as much, and the order of the catalogue then decides, so the same path gives the same first choice. That one is then held, whether or not its raw score was the highest

- 2026-12-24 — The test looks at the path before any tunnel: what crosses it, loss, latency, the largest packet, one stream against four, and whether a flow of ten seconds and more lasts. What it finds chooses the settings to try, one at a time, on the best few: encryption where long flows are cut or slowed, eight connections in place of one where each connection is held back, error correction where packets are lost, a preset with more in flight where the path is long. A grid of every setting would take an hour and find differences that are noise. A setting stays only when it wins in turn against the tunnel without it, by more than either of them moved by itself

- 2026-12-24 — MTU is measured, not guessed from 1400, 1360 and 1280. A datagram that may not be cut up finds the largest packet that crosses the path, and one through the tunnel the largest that crosses it; an interface larger than that is made again at the size that fits

- 2026-12-24 — A tunnel has to last to be first. The leaders carry a paced flow for 12 to 30 seconds, keep a connection idle for at least 40, and are restarted at one end. A flow that is cut leaves the row 30 % of its rate and nothing for steadiness

- 2026-12-24 — On a path that cuts or slows long flows, one tunnel of each look is held before the rounds. A look is what a filter can tell apart: plain TCP, HTTP, TLS, QUIC, plain UDP, each disguise, each raw protocol. What happened to one tunnel of a look is taken to happen to the others of it, so the list is not led by tunnels nobody held. Going down the list one by one took 26 minutes on a path that cuts everything, and ended with an untested tunnel first; now it takes 12. Where nothing lasts, the two best are held again with encryption

- 2026-12-24 — SIT keeps 40 % of its score. It carries IPv6 alone, so a relay can pass on through it only users who connect over IPv6. It was the recommended tunnel between two of the CI's servers, and a tunnel created from it carried nobody. The row and the create window say why

- 2026-12-24 — Every tunnel is offered the same UDP: what the bare path carries. It was offered what its own TCP had reached, or 50 Mbps to a tunnel without TCP, so UDP was ranked by TCP

- 2026-12-24 — A test says before it starts how long it takes and the most it moves, and stays under it. Servers in Iran pay for the traffic. Streams that work together share one budget and end together; a dead stream is followed for its phase and at most two seconds of silence

- 2026-12-24 — "Create tunnel" sends the name of a result, not its settings. The panel takes them from its own stored report, makes a new secret, and picks tunnel addresses and a port free on both servers, first one the test itself used, since that is known to cross the path and the provider's firewall. Settings posted by the page could be any settings

- 2026-12-24 — The maker of a test link may let the other server set up its end afterwards. It is a switch on the link, off until the admin turns it on. The text beside it says that it is as much trust as a pairing code: through a BackPack reverse tunnel the relay's end names what the panel's end connects to, and BackPack has no list to limit that. The leave is held in memory for one hour, ends with the panel or when the maker takes it back, and serves at most five tunnels. The request names a candidate of the catalogue and settings the test tries, a name, a secret, ports to choose from and the ports to forward; the maker's server builds the end itself, picks port and tunnel addresses, and aims it at the address the other server gave when the test began. An end that serves the ports takes no host behind it and none of the ports the server is run through (the panel's, Xray's API, the panel's own bridges, SSH wherever it listens). The link's credential reaches nothing else: the operations of the test answer 410 once it has ended

- 2026-12-24 — What the other server answers is checked as what it asks. The networks and the port it picks have to be from the ranges of the test and among those offered; any other network would have been routed into the tunnel

- 2026-12-24 — A test's ports stay off those a panel holds for itself: the health check, Xray's API and the egress bridges, the relays of TUIC and AmneziaWG. The server that makes the link cannot see them on the other, and one link in thirty could not be run on a full panel

- 2026-12-24 — Both servers must speak the same test (`BenchProto` 2 and the same catalogue). An older panel is refused in the first call, with the versions of both. A candidate that one side does not know used to fail in the middle of a test, as if the path had stopped it

- 2026-12-24 — A dialling relay behind a firewall reaches the panel's tunnel port without the admin opening it: a tunnel that knows its other end's address (`peerAddr`, set on tunnels made from a test) opens its port to that address alone, in the same way the test does. A tunnel whose peer is not known opens nothing, as before

- 2026-12-24 — A second kernel link of one kind between the same two servers is refused when it is saved, unless a key tells the two apart. The kernel holds one; the second was saved and then stood in the list as broken

- 2026-12-24 — The panel removes the firewall rules BackPack makes for its `pck` and `sni` ends. BackPack, stopped by a signal, lists them and exits before it deletes any, unless the other end was stopped first. One of them drops the resets of whatever uses the port next

- 2026-12-24 — No new `pck` or `sni` end is put on a port whose connections are still closing. BackPack takes them for an occupied port and stays down for up to a minute. The server that would listen refuses the port by name, and "Create tunnel" goes on to the next

- 2026-12-24 — A BackPack process holds the reading end of its own log. With the panel killed, its next line ended it by SIGPIPE, before it had cleaned up. The next panel now waits for such processes to end, five seconds at most, before it starts tunnels: they held the ports

- 2026-12-24 — GRETAP and IP6GRETAP links are made with an address derived from the pair and the side. udev replaces an address the kernel drew, moments after the link is made, and the other end sends to the first until its neighbour entry expires: about one new link in two carried nothing for up to a minute. Links that exist are left as they are

- 2026-12-24 — The faults of a filtered path are made in user space for the tests (`deploy/test/pathimpair`): a TUN device in each of two namespaces and a program between them that delays, loses, limits each flow, cuts or slows it after so many bytes, blocks a protocol or narrows the path. netem is missing from many hosts, and cannot cut a flow after some megabytes

- 2026-12-24 — A range of ports over BackPack is written the way BackPack reads it: bare when it keeps its numbers, else each port with its own target. It hands the text after the `=` to the client end for each port, so `2053-2096=2053-2096` never carried a connection over a reverse tunnel, on 1.8.5 as on 2.1; an address before a range stops 2.1 altogether, which took down a tunnel whose group forwards one

- 2026-12-24 — The client end of a 2.1 `pck` tunnel reaches other machines (`pck_remote_targets`) only while a port of the tunnel names one. Without it BackPack serves the client end's own addresses alone, and that is the better rest

- 2026-12-24 — What is headed for a tunnel's far end leaves through that tunnel or is dropped. While a tunnel's interface was gone its users' packets went out by the default route, in the clear and past the masquerade, and conntrack held each living client to that after the tunnel was back

- 2026-12-24 — A change of a tunnel its group could not use is refused, for every save, import and move, with the group and the reason. A group that did not work before does not stand in the way

- 2026-12-24 — A managed relay is asked before a tunnel is saved. "Create tunnel" on a test's result offers the next port after a refusal, whether it comes before the save or after it

- 2026-12-24 — What a firewall reload took from INPUT is let in again at the next look, at most 15 seconds later, as the tables and FORWARD already were: the port of a tunnel made from a test, the groups of ends without an interface, the health checks

- 2026-12-24 — A group reads the host's connections when its ports or tunnels change or its rules had been gone, not when a measured weight moves, and with the manager free. With 200,000 of them that is half a second, which the page and a failover used to wait for

- 2026-12-24 — An uninstall takes every table named `manifold_<owner>` and every accept tagged `manifold:<owner>`, for both address families. What stayed of a group went on sending its ports to tunnels that were gone

- 2026-12-24 — Of two links of a kind between the same two servers only a second that is on is refused. One that is off, or a pair 0.27 stored with both on, blocks no edit

- 2026-12-24 — `gue-ipip` is refused beside an IPIP link to the same server, on save and in a tunnel test, and `fou-gre` and `xgre` beside a GRE link with the same key. BackPack names this server's address in its links, and the kernel gives arriving packets to the link that names both addresses. Measured on a kernel with the modules: every packet of the plain link then comes in by the other one, so a relay whose FORWARD policy is DROP serves the plain link's customers nothing, although a ping over that link is still answered

- 2026-12-24 — A tunnel saved switched off may name a port that is still closing: only an end that would open it is refused

- 2026-12-24 — A failover moves the connections, not only the rules. A client that keeps sending (WireGuard, L2TP, OpenVPN over UDP) never lets its conntrack entry expire, so it stayed on the dead tunnel for as long as it lived. Entries translated to a tunnel that stopped carrying their protocol, left its group, was switched off, or whose forward changed are deleted; an entry of a tunnel that is only degraded, drained or passed over is left alone, and nothing is deleted while no tunnel answers. A TCP connection that is cut meets the new origin with its next packet and is reset there, so its app connects again instead of hanging

- 2026-12-24 — A sticky group names its hash seed. The kernel draws a random one for every `jhash` rule that names none, so one client's UDP 500 and 4500 went to different origins about half of the time, which is what sticky exists to prevent, and every rewrite of the table moved clients. Clients are now divided over 1024 slots given to tunnels by weighted rendezvous hashing: a tunnel that leaves gives away only its own slots, a weight that changes moves only the difference, and the division needs no memory, so it is the same after a restart

- 2026-12-24 — A group chooses tunnels per protocol. The worst protocol of a tunnel used to decide for all of them. ESP is judged with UDP, because it travels beside the IKE on UDP 500 and 4500. A protocol that never answered while another did ranks below everything measured, since it may only mean a far end older than the health check

- 2026-12-24 — A tunnel that fell waits before it takes new connections again: 15 s, doubled with every further fall up to 5 min, forgotten after 10 min without one. The wait is skipped when nothing better answers. When nothing answers at all the group stays on the tunnels it was on, rather than going back to every member as before: those had been found dead earlier

- 2026-12-24 — Weights are the admin's or measured. Measured ones come from latency, loss and how much each tunnel carries against its share, and a tunnel that queues or loses under load gives share away until it stops. They move at most 5 points in 10 s and never fall under 3. The data path stays in the kernel: a weight is a number of slots, or of turns, in an nftables map

- 2026-12-24 — Rules are changed in place. A table is flushed and refilled in one transaction and keeps its named counters; FORWARD and INPUT accepts are compared and only the difference is added, new ones first. Before, every change of one port removed and re-added the accepts, which on a host with a DROP policy stopped all users of that tunnel for the time of it

- 2026-12-24 — A forward takes only what is sent to this host (`fib daddr type local`). Without it a server that is a relay and also serves VPN users sent their traffic to the forwarded port of any site into the tunnel. A kernel without `nft_fib` refuses the whole table for that match; there the table is written without it, with one warning in the log, and the relay forwards as widely as before

- 2026-12-24 — The rules are looked for at every tunnel reconcile and written again when a firewall reload flushed them; they used to stay gone until the panel restarted

- 2026-12-24 — A port for a machine behind the far end crosses the tunnel under its own number, and the far end sends it on from its own address. No route is added on the relay, which would have pulled the relay's own traffic to that address into the tunnel. Loopback on a tunnel with an interface and link-local addresses (the clouds' metadata services) are refused. Host names are refused, since nftables would resolve them once

- 2026-12-24 — Several targets for one port on one tunnel are not offered. BackPack tries backends in turn only for TCP and nothing checks them; a group does it across tunnels with health checks

- 2026-12-24 — A relay says what it can do in a header (`X-Manifold-Tunnel-Features`), and what an older one would run wrongly is refused before it is saved. The product version is not used for it, since two builds of one version can differ. Ports switched off never reach an older panel: they travel apart in a pairing code and are left out of a placed group

- 2026-12-24 — A path is down after three echoes lost in a row as before, but the next echo after a lost one follows in a second and waits four times the path's usual round trip (1 to 2 s). An outage that ended no longer counts as loss of the path that came back, and a tunnel none of whose first echoes was answered yet reads as connecting

- 2026-12-24 — A full account is judged before anybody is refused. A phone that changed networks or an app that crashed left a session the server still believed in, and its own next login was refused for as long as that session lived: 58 s and 14 refusals on OpenVPN. The seat ledger now opens a contest: the login waits, the devices in its way are asked for a sign of life (a datagram to the discard port of their tunnel address, which their system answers by itself) and their counters are read, and a device that proves to be gone loses its seat. A device that is alive keeps it, so a second person is refused as before, after 2 to 4 s instead of at once. The rejected alternative, letting the newest login win, would have let two people take turns on a single-user plan.

- 2026-12-24 — A login waits up to 30 s on OpenVPN and 20 s on L2TP. An OpenVPN client waits 60 s for an answer. What the L2TP clients of Windows, macOS, iOS and Android allow could not be tested, so L2TP stays well under it.

- 2026-12-24 — The OpenVPN profiles for other apps name the device (`push-peer-info`), so the same device coming back replaces its own session without a contest. The profile given to DT Connect is unchanged: it can add `push-peer-info` and a `UV_DEVICE` of its own when it wants the same.

- 2026-12-24 — Devices that share one WireGuard key are left to WireGuard (the owner's decision). A version that kept a key to its first device was built and removed. What the panel still does is the user limit itself: a peer whose account is connected over another protocol or location is held off its interface, and its handshake there, read from a packet socket and opened with the server's key, has the other connection questioned. A phone that changed location is back after about 15 s instead of 57 s.

- 2026-12-24 — Refusals are kept in memory with their reason (user limit, wrong login, expired, traffic used up, switched off, device limit, IP limit): the last day, ten per account, 2,000 per server. They are gone after a restart, on purpose: they answer "why can my customer not connect right now", and a table of failed logins would grow with every scanner.

- 2026-12-24 — A client that is switched off loses its own Xray connections, not everybody's. The core ends no session when it drops a client, so every client that ran out restarted Xray for all. The kernel closes what the TCP listeners of his inbounds accepted from his addresses. If he is still there, it closes what comes from tunnels ending on this host, then everybody's on that listener. Who is served is read again before each step. A client over UDP or a unix socket goes straight to a restart of the core, since the kernel cannot close those. One restart serves all who wait

- 2026-12-24 — An Xray inbound that goes off ends its sessions. The core ends those of a UDP inbound itself, and none that a TCP listener accepted. The kernel closes those, for that inbound's address and port only

- 2026-12-24 — The newest login of an app goes first. An app that gives a login up and dials again left one in line each time, and the seat went to the oldest. Logins count as one app's when they name the same device or, where none is named, come from one address. Under a limit of two or more the older one stays in line, since customers behind one relay share its address

- 2026-12-24 — The IP limit blocks at the public port in front of an inbound: the shared port or the fallback parent. Behind a CDN or a proxy that hands on the address no firewall here sees the customer, and the client window says so

- 2026-12-24 — On a node the master decides whether sessions are ended. A node keeps the default of "restart Xray when a client is switched off", which its admin never sees, so the master's push carries the master's setting (`X-3x-Master-Push: ends`). An older master sends `1` and restarts the node itself, as before.

- 2026-12-24 — Quotas are watched between two collections. Engine traffic is collected every 10 s; accounts with unbilled traffic are looked at every 2 s, and what is found spent is billed and cut there. Collecting everything every 2 s would have cost a write per account and round.

- 2026-12-24 — The IP limit spares whoever is not one customer: the panel's own tunnel ends, relays and nodes, and every address at which three or more clients were seen. An IPv6 /64 counts as one device. An address a phone has left is not banned.

- 2026-12-24 — The IP limit works without Fail2ban. Where its jail is not installed (`manifold iplimit install`), the panel drops the surplus address at the client's inbound ports with a table of its own (`manifold_iplimit`), for ten minutes. **This changes what an update does**: a server without the jail had IP limits that were stored and not enforced, and enforces them from this version on. `XUI_ENABLE_FAIL2BAN=false` still switches enforcement off.

- 2026-12-24 — A new device may take the slot of one that is not used any more: unseen for 30 days, or the same model and system unseen for 48 hours, which is what an app installed again looks like. New devices are registered one after another; on PostgreSQL eight at once had taken seven slots under a limit of one.

- 2026-12-24 — A spent reseller allowance switches its users off within 5 s instead of a minute.

- 2026-12-24 — A new speed limit reaches V2Ray users at once. It needs a route per user in Xray's config, and nothing rebuilt the config when a limit was set: a user given 10 Mbit/s still ran at 5 Gbit/s 70 s later. The 5-second sync compares the limited users Xray serves with those it was configured for and applies the difference through Xray's API. Connections opened before the limit keep their route: closing them would, behind a relay, close everybody's.

- 2026-12-24 — The speed limit stays a policer in nftables. Measured with iperf3 it gives 94 to 104 % of the sold speed in most cases at 30 and 120 ms (78 % at worst, one upload stream at 100 Mbit/s), so shaping would cost queues per user for little. The table costs a packet the same with 2 limited users as with 20,000. The kernel adds one second of the rate to the configured half second of burst: a user who was idle runs up to 1.5 s of the rate ahead.

- 2026-12-24 — An admin ends one session, not the account. A disconnected OpenVPN client is told to stop, an L2TP link is closed and a WireGuard peer is kept off for a minute; an app that reconnects by itself may come back, and the window says so.

- 2026-12-24 — A stopped engine is read before it is gone. Every stop, restart and panel update lost what had passed since the last poll, and Xray and MTProto took the first reading of a new process for a baseline and lost that too. OpenVPN now ends with the panel still attached, so every session reports its exact total; L2TP waits for pppd's last word; WireGuard, Xray and MTProto are read once more right before they stop. What a stop yields stays with the manager until the next collection or, at the panel's own shutdown, is written before it exits. The panel's e2e test billed 1,092 of 41,120 bytes used right before a restart with the old code, all of them with the new

- 2026-12-24 — One pace for restarts, `internal/upkeep`: at once, then after 10, 20, 40 and 60 seconds, from the start again after a minute of running. An engine that crashed waited for the next ten-second tick, and one that could not start was started every tick forever, Xray included. The reason of the last failure is kept and shown on the Inbounds page and in `GET /panel/api/inbounds/engines` (`failures`); before, it stood in the log only, and for WireGuard it was not even the reason but the last line `wg-quick` had printed while cleaning up

- 2026-12-24 — OpenVPN over TCP sends small packets at once (`tcp-nodelay`, also pushed) and keeps a tunnel packet within one TCP segment (`mssfix 1400`, on the server only). Over an 80 ms path at 50 Mbit/s the ping under load fell from 168 and 204 ms to 82, and thirty downloads of 100 kB from 28 to 13 seconds. `tcp-nodelay` alone cost bulk throughput, so the two go together. No profile changes: the server sets its side and pushes the rest

- 2026-12-24 — OpenVPN over UDP runs with `fast-io` and 1 MiB socket buffers: 7.7 to 5.3 CPU seconds per GB down and 8.0 to 5.3 up. The buffers count when the process is not scheduled for a moment: with a server that stood still 30 ms in every 230, upload loss fell from 14 to 8 per cent. The kernel caps them at `net.core.rmem_max`, which `manifold tune on` raises

- 2026-12-24 — Data-channel offload for OpenVPN stays off. Whether its counters reach the management interface could not be shown, and billing comes first

- 2026-12-24 — WireGuard is driven over netlink where the kernel has the module, and with `wg` where it does not. A tick and a changed client set cost one or more processes each, so a thousand peers took five seconds to add. They go in batches now: 4.85 to 0.37 s to add, 3.66 s to 53 ms to remove (measured with wireguard-go, where one `wg` call carries the batch). A peer whose addresses or preshared key change is changed in place and keeps its session

- 2026-12-24 — L2TP: strongSwan no longer replaces a connection because a second one comes with the same identity (`unique = never`), leaves rekeying to the client (`rekey_time = 0s`) and clears a peer that stopped answering (dead peer detection after 30 seconds, gone after 120). Two phones behind one address threw each other out, a phone that left kept its IPsec state for hours, and phones and Windows are known to mishandle a rekeying the server starts. Shown by a second IPsec dial in CI; no phone has tried it

- 2026-12-24 — A client that Xray stops serving is cut alone, by having the kernel close its TCP connections. Only a restart ended them before, and it ended everybody's. First the connections from the addresses the core counts the client at; if it is still there, those handed over by a tunnel that ends on this host, since the core keeps no record of 127.0.0.1; then all connections on the client's ports; a restart only if that does not end it, as on a port that speaks UDP. Closed over netlink by the socket's own cookie, so never a socket that took its place. The setting `restartXrayOnClientDisable` keeps its key and has a new name on the page, since a restart is now the exception

- 2026-12-24 — The next Xray config is written and checked before the running core stops, and the core's version is asked for once per binary. Both happened while the ports were closed

- 2026-12-24 — `manifold tune on|off|status` sets the host's network up for many users: socket buffer ceilings, queues, BBR with fq, MTU probing, the size of the connection table and its timeout for UDP. It only raises. Its file sorts before every other in `/etc/sysctl.d`, so whatever an admin sets elsewhere wins, and it records what each value was, so `off` puts it back unless somebody changed it since. The installer runs it on a first install (`--no-tune` leaves it out); an update never does, it names the command, because changing a running server's kernel is the admin's decision

- 2026-12-24 — The service gets its limits from the unit: 1,048,576 open files (OpenVPN and xl2tpd keep the soft limit they are given, 1024), no limit on processes (each L2TP session is one) and `OOMPolicy=continue`. Without the last, one engine killed for memory took the panel and every other engine down with it

- 2026-12-24 — Looked at and left alone, for want of a measured gain: OpenVPN's `tcp-queue-limit` and `txqueuelen`, its cipher order, Xray's policy levels and socket options, TUIC. OpenVPN stays one process per inbound, so one inbound uses one core; two inbounds use two

- 2026-12-24 — A body that an app reads holds proxies only: raw, Xray JSON, Clash and sing-box leave WireGuard, AmneziaWG, OpenVPN and L2TP out, on the main link and on each format's own link. The rule is what is asked for, not who asks: the HTML page (`Accept: text/html` or `?html=1`) shows everything, any other answer is a body for an app. A list of app names would miss the next app, an app that hides its name (v2rayN's downloader sends a random word) and every desktop one. The entries are left out before the body is built, and proxy groups, selectors, routing rules and balancers forget their names, since Clash and sing-box refuse a whole profile over one missing name

- 2026-12-24 — A plan with nothing but WireGuard, OpenVPN or L2TP gives a proxy app one entry that connects to nothing and says to open the link in a browser (`subVpnOnlyTemplate`). v2rayNG, v2rayN and NekoBox treat an empty list as a failed update: they show an error and keep the old, dead entries

- 2026-12-24 — `subWireguardUserAgentRegex`, empty by default, names the apps that still get WireGuard and AmneziaWG. The panel's own outbound subscription (`manifold-outbound-sub/1.0`) always does, since an outbound can be a WireGuard peer. A panel that adds this one's link to a client as an external subscription asks as `v2rayNG/1.8.5` and gets proxies only, unless the pattern names it

- 2026-12-24 — One definition of speed for every engine: bytes over the time that really passed between two readings of the engine, across four seconds. The old number was what a billing job booked, over a fixed five seconds: jobs of ten seconds showed double, a late flush showed a spike, and WireGuard, OpenVPN, L2TP, MTProto and AmneziaWG had no number at all. The meter reads the engines' running totals and never the billing deltas, so watching changes no invoice

- 2026-12-24 — A gap longer than two missed readings starts a counter anew. OpenVPN reports only when a packet passes, so the last bytes of a download come with the keepalive ten seconds later; averaged over the silence they showed as a speed nobody had. Under 200 bytes per second a session only keeps itself open and is shown idle

- 2026-12-24 — Speeds are read only while somebody looks: a page over the socket, or the API. Every two seconds, first after three; 15 seconds after the last look it stops and forgets. A panel nobody watches pays nothing

- 2026-12-24 — Xray runs with `XRAY_BUF_SPLICE=disable`. With XTLS Vision the kernel moves the bytes and the core's counters stand still until the connection ends: an 80 MB download showed 11 kB for nine seconds and then 80 MB at once. That is not only a speed that is missing: a quota could be passed by the length of one connection. The price is measured: 0.58 instead of 0.31 CPU seconds per GB, about 3 % of a core per Gbit/s more. An operator who sets the variable for the panel's service keeps their choice

- 2026-12-24 — The websocket sends each account only what it may read. It was closed to accounts without `pool:read`, so a reseller had no live page, and an operator limited to its own users received everybody's online state and usage, which only the page hid. A connection now has an audience from its role, read again with every ping, so it ends with the session and narrows with the account

- 2026-12-24 — A live frame holds what one page shows: the inbounds, the users in view (at most 500) and the fastest few (at most 50). Sending every user's speed to every page grew with the customers

- 2026-12-24 — No Prometheus gauge for speeds. A scrape every 15 to 60 seconds already has the byte counters, and `rate()` over them is the better number; a gauge would keep the sampler running for good

- 2026-11-27 — WireGuard without an MTU of its own runs at 1280, the official apps' value, on the server and in every config; OpenVPN keeps its 1460-byte path. An audit of a live service found clients whose networks split the 1440-byte packets of 1380 and dropped every second fragment, so large pages and uploads stalled. A WireGuard config whose client names no keepalive carries 25 s (an explicit 0 still means none): relays and mobile NATs forget idle UDP mappings in 30 to 120 s

- 2026-11-27 — WireGuard, OpenVPN and L2TP inbounds on one host get networks that do not overlap: a save that overlaps another such inbound's is refused, and a new inbound that names none is moved off the engine's default to the next free network of its size, around the host's own networks too. Two inbounds on one /20 sent every reply out of one interface, so the other's users had a handshake and no data

- 2026-11-27 — Removing or disabling a client restarts Xray only while the core's connection-based online stats show that client connected; RemoveUser already ends what an offline client could do. Every restart dropped all users' sessions, the WireGuard inbounds steered through Xray among them. A core without those stats still restarts as before

- 2026-11-27 — A tunnel group prefers members fully up over degraded ones (loss above 20 % or delay above 800 ms), then healthy backups, then degraded members and backups. Degraded members kept their share of every client while a healthy member sat beside them. A new tunnel starts as BackPack layer 3, listed first, since it gets through filtered paths and can join a group

- 2026-11-23 — Packet size is decided for the whole path, not per hop. A VPN inbound that names no MTU gets one that fits a 1460-byte path, 1500 less one 40-byte layer (IPv6, DS-Lite, 464XLAT), which a GRE, IPIP or SIT relay at its default MTU also carries: WireGuard 1380, OpenVPN over UDP `tun-mtu 1388` and `mssfix` of the MTU plus 24 (at most 1412). The same size goes into the server and every link, config and profile, since an app left without one picks its own (1420 for most WireGuard apps, a 1480-byte packet a 1476-byte GRE link fragments). The form no longer seeds WireGuard with 1420. A kernel link without an MTU takes its uplink's less the exact outer headers, a GRE key included, read with `ip route get`; on a 1500-byte uplink without a key the number is the one used before, so links are not remade. Every forward of a relay and every VPN inbound's NAT table clamps the MSS of the connections crossing it to the smaller MTU of their two routes (`tcp option maxseg size set rt mtu`), so TCP fits a narrower link without relying on ICMP; with users' addresses kept the client end advertises its uplink's MSS, which only the relay can fit to the tunnel. The panel does not work out a smaller size per inbound from the tunnels it sits behind: a node's links are rendered by the master, which cannot see the node's tunnels, and server and client must agree.

- 2026-11-19 — A tunnel group's members may be followed by backups that carry its ports only while no member answers, and a balanced group may hash the client's address (`jhash ip saddr`) instead of taking turns (`numgen inc`), so a client's flows all reach one origin, which L2TP/IPsec needs across UDP 500 and 4500. A group's forwards are validated as a kernel link's, since they are the relay's own DNAT rules whatever its tunnels are: UDP alone is allowed, a remapped range is not. A kernel link forwards ESP (`meta l4proto esp`); BackPack cannot carry it. An enabled L2TP inbound on a relay keeps UDP 500 and 4500 from its tunnels' forwards.

- 2026-11-19 — The app frees a seat by saying it left (`POST <sub>/app/v1/disconnected`), since WireGuard has no goodbye and an OpenVPN 2.6 server closes a session five seconds after its own. The panel the app signed in to works out which servers hold that location's inbounds of the protocol, cuts what it holds there at once, and the master passes the rest to the node in its next plan, no longer counting it meanwhile. It names WireGuard by account, location and protocol, OpenVPN only by the tunnel address the app was given, and does nothing for L2TP, which hangs up by itself, so a device can never free another device's seat. A cut WireGuard peer's past traffic no longer counts; it takes a seat again only when it is heard anew.

- 2026-11-19 — The user limit across servers is kept by the master, not by each node asking it at login: every two seconds `POST /panel/api/seats/sync` (node-sync scope) hands a node its plan and returns its seats, one request per node. The plan is what each account holds on the other servers, counted there against its limit for 30 s, and the seats to cut when an account got in on two servers in the same tick, newest first under its lowest limit. A login never waits on the master, and a node cut off from it counts its own seats, so a master outage refuses nobody it would not refuse alone.

- 2026-11-19 — WireGuard holds a user-limit seat while its peer is heard (received bytes grew in the last minute and a handshake in the last three), and since it has no login to refuse, a full account's peers are taken off every interface it is not connected on, every two seconds, and put back when a seat frees: a second device cannot complete a handshake, instead of connecting and being cut. A limited account's configs carry `PersistentKeepalive = 25` unless the client sets its own, since an idle device that sends nothing would lose its seat. An account created over the API on several WireGuard inbounds gets one key for all of them, as the panel's form already made it; edits keep each inbound's key, as before.

- 2026-11-19 — The user limit is one count per account across OpenVPN, L2TP and WireGuard and across every inbound, kept by a seat ledger (`internal/seats`) that every engine of a server asks before it lets a connection in, instead of each engine counting its own sessions: a single-user account on OpenVPN was let into L2TP, into WireGuard and into the same location's other OpenVPN inbound. First come, first served: a further connection is refused until one ends, a lowered limit cuts the newest seats, and the client's IP plays no part, since behind a relay every user arrives from the tunnel's address. Xray stays under the IP limit. OpenVPN and L2TP use the ledger from this change; WireGuard and the count across nodes follow. A server whose devices vanish frees their seats sooner: OpenVPN `keepalive 10 30` (60 s on the server) and PPP echoes every 10 s with 3 misses, and UDP profiles carry `explicit-exit-notify 1` so a client's own disconnect frees its seat at once.

- 2026-11-19 — The tunnel test is run by one panel against the other through a link, not by a tool run on each server by hand: the panel that imports the link drives the test through the other's API with a credential that exists only in memory and reaches nothing but the test's peer route. Each server builds its own end of every candidate from the candidate's place in the catalogue and two secrets, so that credential cannot make the other server build anything outside the catalogue or aimed anywhere but at the test's other server. The relay measures, as users' traffic enters there, over a protocol of the test's own on the origin's side, on TCP and on UDP, so a UDP-only transport is reported as such and the recommendation can tell tunnels for TCP inbounds from tunnels for UDP ones.

- 2026-11-18 — The database is chosen at install and switched from the `manifold` command in both directions, SQLite and PostgreSQL, as 3x-ui offers. The installer hands PostgreSQL to `manifold db postgres`, so one function sets up the server, the role and its password login, client tools as new as the server, and the panel's boot order after it. A move copies every table with the panel stopped and is undone when the panel does not come up on the other side. A panel on PostgreSQL has no `manifold.db`, so the installer recognises an installed panel by the env file too; before, an update would have treated it as a first install and replaced its login

- 2026-11-18 — A PostgreSQL backup is restored through psql as one transaction, built from pg_restore's own SQL: everything but the device index, then the merge of duplicate device rows, then that index. pg_dump writes a unique index only when it is valid, yet a source whose index was damaged still hands over rows that break it; refusing the whole backup over device records, which merge cleanly, left the owner unable to restore it. Duplicates in any other unique key still refuse the restore and change nothing

- 2026-11-17 — The VPN app signs in on the subscription server with the subscription link and a username, not with an account of its own: every customer who has a link can use it, whatever the plan, and nothing new is sold or stored about them. A device signed in to the app takes a slot of the link's HWID limit, the same table every other subscription app fills, so app devices and iOS devices count against one limit and cannot be used to get round it. The username only guards the app's sign-in; the link alone still serves its configurations to other apps, as it always did

- 2026-11-17 — The relay is a product of its own, Manifold Relay, chosen at the installer's first question, but built from the same code and released with it: both ends of a tunnel speak one pairing format and one relay API, and one code base keeps them in step. It has its own package without Xray, mtg or the geo files, its own pages and menu, a tunnel-scoped token in its install summary, and the managing panel shows each relay's version (sent as `X-Manifold-Version` on tunnel answers) so drift is seen

- 2026-11-17 — The installer and the `manifold` command follow 3x-ui's: a first install from a terminal asks for the port and how to secure the panel (a Let's Encrypt certificate for the server's IP is the default), and `manifold` alone opens a numbered menu. Both stay non-interactive without a terminal, because CI, scripts and the master's SSH node install feed them on stdin. Certificates they get go through the certificate store, so the panel renews them like any other

- 2026-11-17 — An IP address is a certificate name like a domain: ordered under Let's Encrypt's `shortlived` profile, over HTTP-01 only. Renewal and expiry warnings are a third and a sixth of each certificate's own life (capped at 30 and 14 days), not fixed days, which a 160-hour certificate would always be inside

- 2026-11-17 — Addons run outside the panel and reach it only through a scoped token and a webhook, not as code loaded into it: a broken or hostile addon is limited to what its manifest asked for and the installer granted, and uninstalling it is revoking two credentials

- 2026-11-17 — Several origins behind one relay are balanced in the relay's kernel (nftables `numgen` over DNAT targets), not in a proxy process: conntrack keeps each connection on the origin it started on, nothing is in the data path to crash, and failover is a table rewrite driven by the tunnel probes the panel already runs

- 2026-11-17 — Old Marzban/PasarGuard links are verified, not looked up: their tokens carry the username and a signature with the old panel's secret, and a new one was minted every time a link was shown, so no list of tokens exists to import. The panel keeps the secret and checks each token as Marzban did, refusing tokens older than the user's revocation

- 2026-11-17 — Certificates are issued by the panel itself on `golang.org/x/crypto/acme`, already in the module graph, instead of calling acme.sh: one process, errors the panel can show, and renewal that knows which inbounds and nodes read a certificate. The master issues (DNS-01 works from anywhere) and copies the pair to nodes, so a node needs neither a token nor a free port 80

- 2026-11-17 — Metrics are an API route behind `stats:read`, not a second listener with its own secret: tokens already have scopes, an expiry and a rate, and Prometheus sends a bearer token as it is

- 2026-11-17 — Webhooks go through an outbox table, not straight from the bus: a delivery survives a restart, is retried on a schedule, and the log the admin reads is the same rows that are sent. A reseller's webhook is dialled through a connection guard that refuses loopback, private, link-local and shared address space after DNS, because its delivery log shows the answer and would otherwise read this server's own services back

- 2026-11-17 — Scheduled backups reuse the full backup of 0.5.0 and add only where it goes: `internal/backupstore` writes to a directory, to S3 with a Signature V4 signer of its own (checked against AWS's worked example; no SDK), or to a server over SSH through its shell, which works with SFTP-only accounts that keep a shell. Sealing is AES-256-GCM under PBKDF2-SHA256 (600000 rounds, the standard library's), with the header authenticated
- 2026-11-17 — Ingress is a layer-4 router of the panel's own (`internal/ingress`): it reads the ClientHello (reassembled across records) or an HTTP request head, picks a route by SNI or Host and ALPN, and hands the stream on byte for byte, so REALITY behind it still sees the client's handshake. It does not terminate TLS; NX Panel's HTTP-level listeners and routes for the panel itself are not built
- 2026-11-17 — A node is installed over SSH by the panel the admin is signed in to, with credentials used for that job only. The host key is read with a handshake that stops at the key, so nothing is offered before the admin accepts it, and every later login checks that key. The node's self-signed certificate is pinned from the installer's output over that SSH channel, not by a first TLS connection that a man in the middle could answer
- 2026-11-17 — A node's periodic usage limit switches its enabled inbounds off through the runtime and records which, so the next period switches back on exactly those; an inbound the admin had switched off is never turned on by it. The limit reads the per-node usage history, so it counts raw bytes, before the node's traffic multiplier
- 2026-11-17 — Node availability is recorded every five minutes as samples; a stretch with no sample is "not watched", never "down", so a panel restart does not read as a node outage
- 2026-11-17 — API tokens are throttled only when the admin names a rate. A default rate throttled masters that drive nodes with admin tokens
- 2026-11-17 — Subscription links are built from a domain plan: a list of hosts (the first for new links, all accepted), a reseller's own domain, and a wildcard that gives each user a host of its own, `k` and nine base-36 characters of an HMAC of the user and the domain, so one blocked name costs one customer and the name never gives the subscription away
- 2026-11-17 — sing-box is a format of its own (`/singbox/`), built from the entries the Clash format collects and merged into an operator base profile, instead of a second link builder that would drift from the Clash one
- 2026-11-17 — Subscription page themes are Go `html/template` pages in a folder with their files, as the base code's single custom folder already was. Two are built into the binary; a catalogue in this repository (`sub-themes/catalog.json`) lists more, installed into `/etc/manifold/sub-themes` only once every file has arrived and the page parses. NX Panel's own theme catalogue is not used: its themes are written for its data model
- 2026-11-17 — The speed limit is one nftables table per host (`manifold_speed`, `internal/speedlimit`), not shaping inside each engine: Xray has no per-user limiter, and one table gives a user one budget per direction across every engine on the host, the way NX Panel's applies on each node separately. Each user has two `limit` objects; packets find theirs through maps keyed by socket mark (Xray), tunnel address (WireGuard, OpenVPN) and ppp interface (L2TP). A change touches only the entries that moved, because replacing a limit object refills its bucket.
- 2026-11-17 — A limited Xray user's traffic goes out of a socket carrying the mark `0x4e000000 | client id`. After the admin's own rules have decided the target, a stateless dialer (freedom, VLESS, VMess, Trojan, Shadowsocks, SOCKS, HTTP, Hysteria) is copied for the user with the mark set; a balancer, a WireGuard or MASQUE outbound, a chain or an outbound with its own mark is reached through a marked loopback SOCKS hop that hands the connection to the real target. Copies of WireGuard would fight over one peer session. Every copied rule keeps its conditions and order, so the user is routed exactly as before.

- 2026-11-17 — The access model follows NX Panel's: three tiers (main admin, operator, reseller), custom roles that only narrow a tier, and one permission catalogue shared by roles and API tokens. Every API route carries a rule in `internal/web/access/routes.go`; a route without one is refused to everyone, and `TestEveryAPIRouteHasAnAccessRule` pins the table to the router both ways.
- 2026-11-17 — A reseller reaches only the users it owns (`clients.owner_id`). The guard sits in front of the client routes and checks the users a request names before the handler runs; lists are filtered in the handlers. Staff routes (import, export, groups, every-user operations, node sync) are never a reseller's, whatever its role holds.
- 2026-11-17 — A reseller is charged its users' traffic in the transaction that adds it to them, local and node traffic alike, so past traffic stays with whoever owned the user. A minute job starts new cycles and switches a reseller's users off when it runs out, marking them, and switches back on only those when it is renewed.
- 2026-11-17 — Inbounds are one pool, stored under the owner's account (`inbounds.user_id`), also across an ownership handover. The base code stored them under whoever made them and read them back by the signed-in account, which would have shown a second admin no inbounds.
- 2026-11-17 — Two-factor authentication belongs to each account. The panel-wide secret moved to the owner; the login page asks for a code when any account has one.
- 2026-11-17 — Plans are copied onto a user once and leave no link but its group, so editing a plan never changes what a customer bought.

- 2026-11-16 — Tunnels are a subsystem of their own (`internal/tunnel`, tables `tunnel_ends` and `tunnel_relays`), not an inbound protocol: a tunnel carries no accounts, and the relay end has no inbounds at all. The panel that serves the accounts runs the client end; the relay users connect to runs the server end and forwards its ports to the client end.
- 2026-11-16 — Kernel links (GRE, GRETAP, IP6GRE, IP6GRETAP, IPIP, SIT) are Manifold's own code driving `ip` and nftables. DrSaeedHub's Tunnel-Panel, which the owner pointed to, is AGPL-3.0; none of its code is used, only the idea of a pairing code with the sides swapped.
- 2026-11-16 — BackPack tunnels run the unmodified BackPack release binary (v1.8.5, checked against its published checksums) as a child process per end, on a TOML file the panel writes, and are read through the snapshot BackPack writes beside it. BackPack is AGPL-3.0 and asks a modified copy to carry another name; linking or forking it would bind the panel to both, a separate program binds it to neither. NOTICE and README credit it.
- 2026-11-16 — A kernel link outlives a panel restart: its alias records a fingerprint of what it was made from, and a restarted panel that finds the same fingerprint leaves the link up. Tearing it down on every update would cut every user who crosses it. `manifold uninstall` removes the links, their tables and rules.
- 2026-11-16 — A relay masquerades the forwarded ports by default, which always works. Keeping each user's address is offered too, because the device limit and the IP log need it: the client end marks connections that came in through the tunnel and routes their replies back by a table of its own, with loose reverse-path filtering on the link.
- 2026-11-16 — The relay's end is set up either by a pairing code imported there, or by this panel itself through the relay's API with a token of a new scope, `tunnel`, which reaches nothing but the relay's tunnel ends. An end is identified by a pair id, so importing a newer code updates it in place.
- 2026-11-16 — The relay is the same package installed as the tunnel edition (`MANIFOLD_EDITION=tunnel`): no Xray, no subscription server, no account jobs, and an interface limited to the overview, tunnels, settings and API. One code base and one release keep the two ends' versions in step.
- 2026-11-16 — A full backup is a `.tar.gz` of the database (SQLite, also exported from a PostgreSQL panel), the certificates and keys the settings and inbounds point at, and a manifest with the version and public address. A restore first reports, changing nothing, what the move does to every address users' configs carry; whether a config keeps working depends only on that address, because accounts keep their keys and passwords.
- 2026-11-16 — An OpenVPN inbound's certificates are the admin's to choose: issued with a key type (ECDSA or RSA, for routers without ECDSA), lifetime and names, or brought in. Profiles verify the server certificate's own name, stored with the inbound; inbounds saved before keep verifying the old fixed name, which their certificates carry.

- 2026-11-15 — What a subscription looks up and what a client can be handed come from one table of protocols (`linkBuilders` in `internal/sub`). They were two lists kept by hand, and OpenVPN and L2TP were only in one: from 0.2.0 to 0.4.0 the client's windows and the subscription page showed nothing for them, and the address of an account with no other protocol answered 404. The end-to-end scripts had asked for links by email, a route no page uses; they now ask by subscription ID, as the windows do.
- 2026-11-15 — A subscription format only describes what it can: the raw body leaves out an empty link instead of a blank line, the JSON format skips every protocol Xray has no outbound for (it used to emit a config with only "direct" and "block" for MTProto), and an account with nothing a proxy app can import gets an empty list, not a 404.
- 2026-11-15 — L2TP logins are decided by the panel itself, without the embedded RADIUS server of the first proposal. pppd's `winbind` plugin starts a helper for every login and talks to it over a pipe; the helper is the panel's own program, which relays to the running panel over a unix socket, and the panel verifies MS-CHAPv2 against the account's password. No dictionary files, no second listening port, and the same account table that every other decision uses.
- 2026-11-15 — A server holds one L2TP inbound, on UDP port 1701. No L2TP client can be given another port, so a second inbound could never be reached; both are refused on save with that reason.
- 2026-11-15 — IPsec for L2TP is the server's own strongSwan, given one connection through `swanctl`. The panel runs no IKE daemon. The installer installs and starts strongSwan only where no IPsec service exists; next to an older `ipsec` setup it installs nothing, because two IKE daemons cannot share ports 500 and 4500.
- 2026-11-15 — "Require IPsec" is on by default and enforced by a packet filter rule that is installed before the L2TP server listens: UDP 1701 takes only what arrived through IPsec. If the rule cannot be installed the server does not start. Off means sessions without IPsec are accepted as well, while IPsec stays on offer with the same key.
- 2026-11-15 — The L2TP server assigns both addresses of a link. The `ipcp-accept-*` options of the usual xl2tpd examples are left out: with them a Linux client or a router that proposes its own address was accepted and then disconnected.
- 2026-11-15 — The systemd unit no longer sets `ProtectClock`. From systemd 245 to 251 (Ubuntu 22.04, Debian 11) that setting closes every device node but a few pseudo ones to the service, so OpenVPN could not open `/dev/net/tun` under the unit in 0.2.0 and 0.3.0 on those systems. The capability bounding set already withholds `CAP_SYS_TIME`.
- 2026-11-15 — A release is installed on Ubuntu 22.04, 24.04 and 26.04 before it is published, and on each the three VPN end-to-end scripts drive the installed service under its unit with real clients. The two sandbox faults found so far (`NoNewPrivileges`, `ProtectClock`) each showed on one of these versions only, and only with a session.
- 2026-11-15 — `manifold uninstall` removes what the panel wrote into `/etc/wireguard` and `/etc/swanctl`. Those files are rendered from the database; left behind, a WireGuard config kept a private key and a name `wg-quick` would still bring up.
- 2026-11-15 — The installer installs each dependency on its own, so a package one distribution lacks costs only the protocol that needs it.
- 2026-11-15 — The systemd unit no longer sets `NoNewPrivileges`. Ubuntu 26.04 confines `wg-quick` with AppArmor; the profile runs `ip` and `wg` in profiles of their own, and the kernel refuses a change of profile to a process started with that flag, so no WireGuard interface came up under the unit. The capability bounding set stays and already limits what any child can hold.
- 2026-11-14 — Engine order changed once more: kernel WireGuard is built before L2TP/IPsec. It could be run end to end where the code is written, while L2TP needs kernel PPP that only the CI runners have; and it retires the two WireGuard implementations the product does not want.
- 2026-11-14 — The existing `wireguard` protocol became the kernel engine; no second protocol name. Inbounds, clients, links and subscriptions made before keep their keys and addresses. A node says it runs this engine with the `wireguard` capability.
- 2026-11-14 — The panel adds one route per peer and writes `Table = off`. `wg-quick` only adds routes when an interface comes up, so a peer set later would have none.
- 2026-11-14 — WireGuard interfaces go down when the panel stops. An interface left up would serve accounts nobody bills or cuts off.
- 2026-11-14 — A config in `/etc/wireguard` that the panel did not write is never changed. It becomes an inbound only through an explicit import, which keeps the old file as `<name>.conf.before-manifold` and puts the interface back if the inbound cannot be created.
- 2026-11-14 — An imported server keeps its hooks and its own addresses. `PostUp` and its siblings are therefore inbound settings, run by `wg-quick` as root; the panel's own NAT is added beside whatever they set up.
- 2026-11-14 — AmneziaWG is no longer offered for a new inbound. An inbound made before still opens and runs, and the API still accepts the protocol, so upstream's code and tests stay untouched.

- 2026-11-14 — Engine order changed to OpenVPN, L2TP/IPsec, then kernel WireGuard. The owner looked for the first two in the installed panel and did not find them, while the inbound form already offers a WireGuard (Xray's own, and AmneziaWG) that keeps working until the kernel engine replaces it.
- 2026-11-14 — OpenVPN accounts log in with the client's email and password, and the panel decides every login over the management interface. No client certificates: one account then has the same identity on every protocol, and disabling it needs no revocation list and no restart.
- 2026-11-14 — A profile travels as an `openvpn://` link holding the `.ovpn` text. The panel renders it in one place (Go) and the client pages and the subscription page unwrap it, so the two cannot hand out different files. The subscription body that proxy apps import leaves it out.
- 2026-11-14 — An OpenVPN server keeps running when its last account is switched off, so that account is refused in words instead of timing out against a closed port.
- 2026-11-14 — A node tells its master which native engines it has in the capability header, with the protocol name as the token. The panel version cannot carry this: every Manifold release reports the same base version.
- 2026-11-14 — The panel starts without its subscription server when that port is taken, and the installer moves the port at first setup. Installing next to another panel used to leave a service that died on every start.

- 2026-11-14 — Installing works like other panels: one `bash <(curl …/install.sh)` command that downloads the latest release from its public address. A release is cut by changing `product_version` on `main`; the workflow builds, test-installs and publishes it, then installs the published release once more on a clean machine.
- 2026-11-14 — The repository is public. The installer needs no token; `MANIFOLD_TOKEN` remains for a private copy.
- 2026-11-14 — The panel never updates itself. The code that downloaded and ran an updater is removed; updates go through `install.sh` (`manifold update`). The update routes and the node fan-out remain and answer with a refusal, so masters and nodes keep one API.
- 2026-11-14 — Two versions. `product_version` (0.1.0) is what people see and what release tags equal. The base version stays, because a master gates protocols on the version a node reports.
- 2026-11-14 — Operators use `MANIFOLD_<NAME>` variables; the code keeps reading `XUI_<NAME>` and start-up copies one onto the other. Internal identifiers a user never sees (the Go module path, `XUI_` reads, `window.X_UI_*` globals) are kept to keep upstream merges cheap.
- 2026-11-14 — Manifold installs natively under systemd from release packages built by CI; Docker remains as a second path. The installer downloads through the GitHub API, or installs from a local package file.

- 2026-11-14 — The repository carries only Manifold's own descriptions and guides. The base project's pages, documentation site, media and community files are removed from the product branch and stay readable on `upstream-main`. The same applies to names and links inside the program, which P0 replaces.
- 2026-11-14 — Project name: Manifold. Repository: `FarzadSec/Manifold`, private, a mirror of `MHSanaei/3x-ui` at commit `5297fd3c`.
- 2026-11-14 — WireGuard in this panel is standard kernel WireGuard, driven exactly the way WGDashboard drives it. AmneziaWG is not part of the product.
- 2026-11-14 — Panel first, Mirza Bot after.

## 1. Goal

One panel that serves Xray (V2Ray) protocols, standard WireGuard, OpenVPN and L2TP/IPsec from a single user model, with the management features of 3x-ui plus the documented features of NX Panel, and WireGuard handled the same way WGDashboard handles it.

Order of work: the panel first. Mirza Bot is forked and wired to the panel's API only after the panel is done.

## 2. Source projects (inspected 2026-11-14)

| Project | Stack | Licence | Role here |
|---|---|---|---|
| MHSanaei/3x-ui | Go 1.27, Gin, GORM, SQLite or PostgreSQL; React 19 + Ant Design 6 | GPL-3.0 | **Base — forked** |
| WGDashboard v4.3.5 | Python (Flask) + Vue 3 | Apache-2.0 | Reference implementation for the WireGuard engine; reproduced in Go, not forked |
| nx-panel/panel v0.1.2 | Closed source; node built on sing-box | Proprietary | Feature reference from public docs only |
| mahdiMGF2/mirzabot | PHP ≥ 8.2, MySQL | AGPL-3.0 | Forked in the bot phase |

Why 3x-ui is the base:

- It is the only one of the three panels that is both open source and already multi-protocol: Xray protocols, TUIC, MTProto, Hysteria. It also ships its own WireGuard and AmneziaWG implementations, which this project does not use (see 4.3).
- It already has multi-node management (`runtime.Runtime`, Local or Remote over mTLS), PostgreSQL support, bearer API tokens with scopes, an OpenAPI document, TOTP two-factor login, LDAP sync, a command palette and a PWA.
- It already runs non-Xray engines beside Xray, for example a supervised child process (`mtg-multi` for MTProto, `internal/mtproto/`). WireGuard, OpenVPN and L2TP follow that pattern.
- One account can already attach to many inbounds (`Client`, `ClientInbound`, `ClientGroup`), which is the unified user model this project needs.

## 3. Hard constraints

1. **NX Panel cannot be forked.** Both `nx-panel/panel` and `nx-panel/node` publish only installers, Docker files and docs; their READMEs say the source is not public. The licence forbids modifying, reverse engineering and redistributing. Parity therefore means re-implementing features from its public documentation. None of its code, UI code or assets can be reused.
2. **The three panels cannot be merged at code level** (Go, Python, closed binary). WGDashboard's behaviour is reproduced in Go.
3. **NX serves protocols that Xray does not have**: NaiveProxy, AnyTLS, ShadowTLS, Mieru, Snell, SSH, TrustTunnel, Sudoku, OpenConnect. Matching those needs sing-box as a second core. Not in the MVP; see section 9.
4. **Licences** (not legal advice): the fork stays GPL-3.0, so handing the binary to anyone else (for example resellers who self-host) carries the obligation to offer source. Mirza Bot is AGPL-3.0, which extends that obligation to users who interact with a modified bot over the network.

## 4. Target architecture

```
Manifold (Go, fork of 3x-ui)
├─ Admin API + React SPA            internal/web
├─ Subscription server              internal/sub   links, JSON, Clash, .conf, .ovpn, L2TP credentials
├─ Account model                    one account → many inbounds, shared quota and expiry
├─ Protocol engines
│   ├─ Xray-core                    child process      existing
│   ├─ mtg-multi (MTProto)          child process      existing
│   ├─ TUIC                         in-process         existing
│   ├─ WireGuard (kernel, wg-quick) system tools       NEW  internal/wgquick
│   ├─ OpenVPN                      child process      NEW  internal/openvpn
│   ├─ L2TP/IPsec                   child processes    NEW  internal/l2tp, with the server's strongSwan
│   └─ AmneziaWG, Xray WireGuard    upstream code      not offered, not used
├─ Tunnels to relays                internal/tunnel    NEW  kernel links (ip, nftables), BackPack child processes
├─ Full backup and restore          internal/web/service/migration.go   NEW
├─ Access model                     roles, admins, resellers, plans, audit   NEW
├─ Event bus → webhook outbox       NEW (bus exists, webhooks do not)
└─ runtime.Runtime                  Local | Remote node over mTLS   existing, extended
```

### 4.1 One account, every protocol

WireGuard, OpenVPN and L2TP are added as new inbound protocol types, so they inherit what inbounds already have: clients, groups, quota, expiry, node sync, traffic reset. Their usage is fed into the same `client_traffics` pipeline by a cron job per engine, the way `tuic_job` and `mtproto_job` do today.

### 4.2 Where a new engine plugs in

Files that reference `model.MTProto` today show the integration surface a non-Xray protocol needs:

- `internal/database/db.go` (migration), `internal/database/model/model.go` (protocol enum)
- `internal/<engine>/manager.go`, `process.go`, orphan reaping
- `internal/web/service/inbound.go`, `inbound_protocol.go`, `inbound_clients.go`, `inbound_<engine>.go`, `inbound_traffic_apply.go`, `port_conflict.go`, `client_crud.go`, `client_bulk.go`, `client_inbound_apply.go`
- `internal/web/runtime/local.go` (so node deployments keep working)
- `internal/sub/service.go` (what the end user receives)
- `internal/web/job/<engine>_job.go` (traffic and limits)
- Frontend: `frontend/src/pages/inbounds/form/protocols/`, `frontend/src/schemas/protocols/`, plus the 14 locale files

Since OpenVPN, an engine does not add its own branches to those files. `internal/web/runtime/native.go` holds a `nativeEngine` interface (apply an inbound, remove an inbound) and a table of engines by protocol; the local runtime, the Xray config builder, the traffic-limit dispatch and the client apply sites ask `IsNativeProtocol` and call the engine. A new engine adds one table entry, its `Desired…Instances` query and its job. `internal/egress` gives every tunnel engine NAT and forwarding in a table of its own.

The rules in `CLAUDE.md` keep applying to fork code: every new route is registered in `frontend/src/pages/api-docs/endpoints.ts`, model changes need a migration in `db.go`, and state-changing operations go through `runtime.Runtime`.

### 4.3 WireGuard engine (built, 0.3.0) — standard kernel WireGuard, the WGDashboard way

What WGDashboard v4.3.5 does, read from its source (`WireguardConfiguration.py`, `Peer.py`): one interface per configuration in `/etc/wireguard/<name>.conf`, brought up and down with `wg-quick`; peers applied live with `wg set <name> peer <key> allowed-ips …` and removed with `… remove`; usage and handshakes read from `wg show`; a restricted peer removed from the interface and parked in a `<name>_restrict_access` table.

The engine (`internal/wgquick`) drives the same files with the same tools:

- A `wireguard` inbound is an interface. Its config is `/etc/wireguard/<name>.conf`, where the name is the inbound's own or `mfwg<id>`. The first line marks the file as the panel's; a file without it is foreign and is not touched.
- A changed client set is applied to the live interface in one batch: over generic netlink where the kernel has the module (`kernel_linux.go`), else with one `wg set`, preshared keys on standard input. A changed peer is changed in place. Only a changed port, key, address, MTU or hook brings the interface down and up.
- Each peer belongs to a panel account. Disabled, expired or out of quota means off the interface; renewed means back on. This is WGDashboard's restrict mechanism with the account model deciding.
- Billing reads each peer's counters over netlink (without the module: `wg show <name> dump`) every ten seconds, before any peer is removed and before the interface goes down, into the same traffic pipeline as every other protocol. The netlink reading is written in the dump's format, without preshared keys and allowed addresses, so there is one reader. A handshake in the last three minutes counts as online.
- An interface that does not come up is tried again at the pace of `internal/upkeep`, and its reason is the first error `wg-quick` gave.
- Routes: one per peer prefix, added and removed by the panel over route netlink in one pass (`Table = off`). Interfaces come up side by side at boot. NAT: `internal/egress`, keyed on the interface, so peers outside the server's own subnet are covered too.
- `held_off.go`: while an account has a limit, handshake initiations that reach the host are read from a packet socket (`AF_PACKET` with a filter, so `CAP_NET_RAW`), at most 200 a second, and opened with the server's key to learn the sender. Only a peer held off its interface for the user limit is acted on. Where the socket cannot be opened the panel logs it once and falls back to the minute of silence.
- The interface's addresses are the first host of the inbound's subnet unless the inbound names them. The allocator never hands a named server address to a client.
- Hooks (`PreUp`, `PostUp`, `PreDown`, `PostDown`) are inbound settings and are written into the config.
- Under the systemd unit the engine needs `/etc/wireguard` writable, which the unit grants; the kernel loads the module on the first interface.
- On a node, the node's own panel runs the engine; operations reach it through `runtime.Runtime`.

Taking over an existing server (`foreign.go`, `dashboard.go`, service `wireguard_import.go`):

- The import reads the foreign config the way `wg-quick` does, and peer names from the comments WGDashboard, wireguard-install, wg-easy and PiVPN write.
- From WGDashboard's SQLite database it adds names, usage, private keys and restricted peers. A private key is kept only if it derives the peer's public key.
- The interface is taken down, its config moved aside, and the inbound created under the same name with the same port, keys, addresses and hooks. Peers become clients; names that the panel cannot use as emails, or that are taken, are adjusted and the original kept as the comment.

Not carried over from WGDashboard: scheduled peer jobs (an account's expiry and quota do this), share links with an expiry, endpoint history, per-interface backup and restore, and raw config editing.

Not used:

- **AmneziaWG.** Upstream's code stays in the tree. The inbound form no longer offers it for a new inbound.
- **Xray's WireGuard inbound.** The protocol name now means the kernel engine; the Xray config no longer receives these inbounds.

Requirement: root, the `wireguard-tools` package and the kernel WireGuard module on the host (`NET_ADMIN` under Docker).

### 4.4 OpenVPN engine (built, 0.2.0)

- One `openvpn` server process per inbound (`internal/openvpn`), started with the distribution's `openvpn` package (2.5 or newer). One inbound is one transport, UDP or TCP, on one port; offering both takes two inbounds.
- Keys per inbound, issued by the panel when the inbound is saved and kept in its settings, so backup, restore and node sync carry them: an ECDSA CA, a server certificate and a `tls-crypt` key. An edit that leaves the keys out keeps the stored ones.
- The panel attaches to each server's management socket. `management-client-auth` hands it every login and renegotiation; it answers from an in-memory account table. `management-hold` and `management-signal` keep the server from accepting anyone while the panel is not attached.
- A changed account set is applied to the live server: the table is replaced and the sessions it no longer allows are cut with `client-kill`. Only a changed port, transport, subnet, DNS list or key restarts the process.
- The user limit is the account's `userLimit`, kept by the seat ledger (4.24). A login to a full account waits for its verdict, up to 30 s. The panel reads `status 3` before it judges, so bytes that arrived from a dead session are not taken for a sign of life. A refused user whose password was right is told why: the maximum number of devices, expired, traffic used up or switched off. `kill` is sent in the forms of 2.6 and of 2.7 (`udp:`/`tcp:`).
- Accounting comes from the management interface's per-session byte counters every two seconds, plus the totals a disconnect reports, into the same traffic pipeline as every other protocol. At a stop the panel stays attached: the first SIGTERM makes the server tell its clients, the second, 250 ms later, ends the wait, and each session's exact total arrives before the process ends. `Manager.owed` holds it until the next collection. Kernel data-channel offload is switched off, because it keeps those counters out of the management interface.
- TCP: `tcp-nodelay`, also pushed, and `mssfix 1400` on the server unless the inbound sets its own. UDP: `fast-io` and socket buffers of 1 MiB. `max-clients` is written for a pool above OpenVPN's default of 1024.
- Every server has a watcher: one that dies is started again at once, then at the pace of `internal/upkeep`. Servers start and stop side by side.
- Clients reach the internet through kernel NAT (`internal/egress`): an nftables table per inbound and FORWARD accepts tagged with a comment, both removed with the server.
- The profile embeds the login by default (`<auth-user-pass>`, read by OpenVPN 2.6 and OpenVPN Connect). Per inbound it can be left out for older apps, which then ask for it.
- Since 0.5.0 an inbound also sets `tun-mtu` and `mssfix` on both ends, a limit on the data ciphers, split tunnelling (no pushed default route), the control channel key (`tls-crypt`, `tls-auth` with `auth SHA256`, or none) and extra profile lines, which may not repeat a directive the panel writes or add a script hook. Its key set can be issued anew (`POST /server/openvpnKeys`: ECDSA P-256 or P-384, RSA 2048 or 4096, lifetime, CA and server names) or brought in, and the form shows each certificate (`POST /server/openvpnCertInfo`). Changing any of these makes the profiles handed out before stale; the form says so.
- Not built: IPv6 inside the tunnel, client-certificate logins and static addresses per account. Steering into Xray routing is in 4.22.

### 4.5 L2TP/IPsec engine (built, 0.4.0)

- One `xl2tpd` per server (`internal/l2tp`), started by the panel on files of the inbound's own under the bin folder, so it shares nothing with an xl2tpd service of the distribution. xl2tpd starts one `pppd` per session. Port 1701/udp is fixed and a server holds one L2TP inbound.
- Logins: pppd requires MS-CHAPv2, which every built-in client offers, and its `winbind` plugin starts `manifold l2tp-auth <socket>` for each one. That short-lived command relays the challenge and response to the running panel over a unix socket; the panel verifies them against the account's password and returns the session key. The account's email is the user name.
- Sessions: pppd runs `manifold l2tp-hook up|down` when a link comes up or goes down, which tells the panel the interface, the tunnel address and the pppd process. The panel counts sessions and logins still under way against the account's `userLimit` through the seat ledger (4.24); a login waits up to 20 s for the verdict, and whether a device still speaks is read from the interface's counters and from what its pppd has read. Usage comes from the interface's counters every ten seconds plus the totals pppd reports at the end, and the sessions of an account the panel no longer serves are cut by signalling their pppd. When the server stops, the panel hangs up every session, waits for the totals and only then ends xl2tpd (`farewell.go`); a pppd whose xl2tpd died is ended as well.
- IPsec: one `swanctl` connection, `manifold-l2tp`, in `/etc/swanctl/conf.d/`: IKEv1 with the inbound's pre-shared key, transport mode, limited to UDP 1701, with the IKE and ESP offers of Windows, macOS, iOS and Android. `unique = never`, `rekey_time = 0s` on the connection and its child, and dead peer detection every 30 s with a timeout of 120 s, which clears the peer. strongSwan itself is the server's service; the unit starts the panel after it.
- pppd runs with `novj`: header compression gains nothing here and some clients mishandle it.
- The guard: with "Require IPsec" a rule in a table of its own drops what reaches UDP 1701 without having arrived through IPsec (`egress.RequireIPsec`). It is installed before xl2tpd starts, and a failure to install it stops the start.
- Clients reach the internet through the same kernel NAT as OpenVPN (`internal/egress`).
- An account is handed out as an `l2tp://user:password@host?ipsec=…&psk=…` link, rendered in Go. The client pages show it as the four values a device asks for; the subscription body that proxy apps import leaves it out.
- The unit allows `AF_PPPOX`, so that xl2tpd hands sessions to the kernel, and lets the panel write `/etc/swanctl`.
- Not built: IKEv2 from the same strongSwan, a `.mobileconfig` for Apple devices, a key per account, IPv6 inside the tunnel, several devices behind one public address (strongSwan's `connmark` plugin is the known answer), and L2TP in the container image. Steering into Xray routing is in 4.22.

### 4.6 Access model (built, 0.6.0)

- Accounts (`users`) carry a tier, an optional custom role (`roles`), the owner flag, their own two-factor secret and, for a reseller, its allowance: volume per cycle (weekly, monthly or yearly from a day), expiry, user limit, may-edit, plans-only with allowed plans, allowed inbounds, and branding (profile title, support link, announcement) its customers' subscriptions use.
- Permissions (`internal/web/access`): `users`, `plans`, `nodes`, `tunnels`, `pool` (inbounds, hosts, outbounds, routing), `settings`, `stats`, `tools`, `services`, `admins`, `tokens`, `backup`, `audit`. A role keeps a subset of its tier's; a role's caps (users per account, devices per user, plan length) hold over the account's own values.
- A role's users scope (`users_read_scope`, `users_write_scope`: all or own; a reseller is own/own) decides which users `guardClientAccess` lets an account reach; staff routes stay shut to an own-scoped account for that access. (0.17.0)
- Role bounds (`min/max_user_bytes`, `min/max_plan_days`, `min/max_devices_per_user`) are held by `ClientAccess.CheckChange` on create, on the limits an edit changes and on a bulk adjust as it would leave each user; a ceiling refuses an unlimited value. (0.17.0)
- `ReachOf` gives the plans and inbounds an account sells from: the stricter of a reseller account's lists and its role's (`plans_only`, `allowed_plan_ids`, `inbounds_limited`, `allowed_inbound_ids`). (0.17.0)
- `users.granted_permissions` and `denied_permissions` change one account's set after its role, inside its tier; denying a read also takes its write; the owner is never narrowed. (0.17.0)
- `users.disabled` refuses an account at login and per request (`ErrAccountDisabled`); a role's `lock_when_limited` refuses a reseller out of allowance (`ErrAccountLimited`). `ResellerService.Enforce` switches an account's users off when its allowance runs out (unless its role has `keep_users_when_limited`) or it is switched off (when its role has `users_off_when_disabled`), recording it in `users.users_off`, and restores exactly the users it marked. (0.17.0)
- API tokens of the admin scope act as one account, below its tier, with fewer permissions and, when set, their own requests per minute; a token without one is not throttled, since masters drive their nodes with admin tokens too. The machine scopes (`monitor`, `node-sync`, `node-admin`, `tunnel`) keep their allow-lists and act as the owner.
- `api_tokens.max_requests` caps a token's lifetime requests; `Spend` counts a capped token in one conditional update per request and deletes it at the cap when `delete_on_limit` is set; `last_used_at` is written at most once a minute for an uncapped token. (0.17.0)
- Plans (`plans`) fill a new user's limits, length (fixed or from first use), reset, inbounds, group and name prefix or suffix.
- The audit log (`audit_entries`) always holds sign-ins, failed and new-address sign-ins and two-factor changes; while change logging is on, every change a person makes, with secrets redacted, kept for the retention (90 days by default).
- Pages: Admins, Roles, Plans, Audit log; the users page gains an owner column, an owner filter, change owner, a plan picker and, for main admins, an owner picker; a reseller's overview shows its allowance and users; every account has its own password and two-factor dialog.
- `GET /panel/api/server/speeds` needs `users:read`; inbounds and totals in it need `pool:read`. An account that reads its own users only gets those. `monitor` and `node-sync` tokens may call it; a `monitor` token gets no users.

### 4.7 Events and webhooks (built, 0.10.0)

3x-ui had an in-process event bus with 8 events and Telegram, Discord and email notifiers on top. Manifold adds:

- User events from two sources. Changes through the API (`user.created`, `user.updated`, `user.deleted`, `users.bulk_changed`) come from a middleware that publishes only after the handler answered success. What traffic and dates do to a user (`user.enabled`, `user.disabled`, `user.expired`, `user.expiring` a day ahead, `user.limited`, `user.quota_warning` at 80%, `user.first_connected`, `user.traffic_reset`) comes from a watcher every 15 seconds that compares each user with its last look; a user's first look only records it.
- `node.usage_stopped`/`node.usage_resumed` and `backup.succeeded`/`backup.failed`.
- `webhooks` (HTTP, ntfy or Bale; an event list, empty for all) and an outbox, `webhook_deliveries`: one row per webhook per event, written by a bus subscriber, sent by a delivery loop with a backoff of 30s to 8h over eight retries, kept a week. An HTTP delivery is signed: `X-Manifold-Signature: sha256=HMAC-SHA256(secret, "<timestamp>.<body>")`.
- A reseller's webhooks hear only about its own users and may only reach public addresses.

This is the contract Mirza Bot will sync against.

### 4.8 Tunnels (built, 0.5.0)

- An end is a row of `tunnel_ends`: a pair id shared with the other end, a name, a kind, a role (client or server), and the settings its kind reads. `internal/tunnel` normalizes it, runs it and reports on it; the tunnel job reconciles every fifteen seconds and after every change.
- Kernel kinds: `ip link add mft<id> type <kind> remote … local … ttl … key …`, the MTU (outer headers subtracted from 1500 when not set), the tunnel address, and the alias `manifold-tunnel:<fingerprint>`. A link without that alias prefix is never touched.
- The server end forwards each listed port, or range, with DNAT to the client end's tunnel address in an nftables table `manifold_tf<id>` (its chains are described below), and accepts the forwarded traffic in FORWARD (`internal/egress`). Since 0.24.0 `reverseForwards` are the client end's own: the same table on the client, DNAT to the server end's tunnel address, always masqueraded; a layer-3 end hands them to BackPack as its `ports`, and a reverse tunnel carries them through its return tunnel (below). `Tunnel.Exposed()` is an end's own list; `ListenPorts` and the port checks read it. With the user's address kept, the client end's table `manifold_tr<id>` marks connections that came in through the link and an `ip rule` sends what carries the mark to a table whose default route is the link.
- BackPack kinds: `<bin>/backpack-linux-<arch>` (1.8.5) or `backpack2-linux-<arch>` (2.1.0), chosen by `settings.engine` (`Tunnel.Binary()`), run as `-c <bin>/tunnels/t<id>.toml` and restarted with a growing delay after it exits; the file is rewritten and the process restarted when the end changes. Both get `skip_optz` and `web_port = 0`. Checked with strace: with `skip_optz` a 2.1 process sets no sysctl and no limit, opens no connection of its own, and writes only in its folder, its status socket `/run/backpack/t<id>.sock` and, for packet carriers, its lock in `/run/backpack-pck`; its layer-3 carriers add an INPUT accept for their interface. Reverse server ends listen on the tunnel port and expose the forwards with `127.0.0.1:<port>` targets on the client end; layer-3 ends create `mfbp<id>` and serve the forwards on the side that has them.
- Who dials with BackPack 1.8.5 (0.26): `dialer` names the role that opens a BackPack tunnel, for reverse as for layer 3 (a reverse end saved before names none and its client end dials). When the relay dials a reverse tunnel both ends run BackPack's `[direct]` engine (relay `iran`, exposing the ports and dialling; client end `kharej`, listening), which takes `tcp`, `stealth`, `ws` and `wss` only, no PROXY protocol, and `nodelay` set as the reverse engine has it. BackPack exposes ports on one side of a tunnel only, so a reverse tunnel's `reverseForwards` run as a second process on the same pair, the return tunnel `t<id>r.toml`: dialled by the same side, on `tunnel.ReturnPort` (the tunnel port + 1, − 1 at 65535) with a secret derived from the tunnel's (`returnToken`), as `[direct]` with the client end exposing when the client end dials (its transport mapped to the nearest of the four, kcp/quic/udp/pck/xdi refused) and as `[server]`/`[client]` when the relay dials. Both ends derive port and secret, so nothing new is stored. `tunnelPorts` (tunnel port and return port on the side that does not dial) go into `ListenPorts`, and a forward on one of them is refused at either end. The direct engine writes no `connected` flag in its snapshot, so its state comes from an established TCP socket of that process on the tunnel port (`holdsConnection`, `/proc/<pid>/fd` + `/proc/<pid>/net/tcp*`); a return tunnel that stopped, or is not connected 45 s after its start, makes the end degraded. Pairing codes are version 2 only when a reverse tunnel needs this (relay dials, or client end ports): an older panel refuses such a code instead of running the wrong end. The udp transport exposes its ports over UDP alone: TCP forwards on it are refused and a stored TCP+UDP row reads as UDP. BackPack ignores the PROXY protocol on ws, wss and udp, so the end turns it off there.
- Engine 2 (`engine_v2.go`): `transportsV2` and `carriersV2` say of each protocol which side dials, what it listens on, which options it takes, its MTU range and the programs it runs; `normalizeV2` refuses what is not in them and clears what does not apply. `engine_v2_render.go` writes the file. The numbers are those BackPack's own Setup writes (`testdata/backpack-v2-setup.json`, 138 files made by the real 2.1.0), since in 2.x the preset is only a label. Four of them, `mux_version`, `mux_con`, `mux_recievebuffer` and `mux_streambuffer`, are fitted to the server by `fitMux` (`budget.go`): a share for each of a thousand slow users within a quarter of its memory, and a relay's session buffer with room for all its streams, so that none waits for another's. The two ends must agree on `mux_version` alone. `clearV2` keeps a 1.8.5 row free of every new field.
- Reverse, dialled by the client end: `tcp`, `tcpmux`, `stealth`, `ws`, `wsmux`, `wss`, `wssmux`, `native`, `xhttp`, `vision`, `kcp`, `quic`, `udp`, `pck`, `xdi`, `sudoku`, `ledger`, `tide`, `chameleon`. The three HTTPS ones carry TCP only and run BackPack's `tcp` engine behind a helper on a loopback address derived from secret and port. Direct: `pck` (ports only), `sni`, `xdi`, `spoof`, `masque`, `awg`, `fou-gre`, `gue-ipip`, `xgre`. `spoof` and the last three name each server's address on the other; `awg` and the last three are tables of BackPack's own (`[awg]`, `[kernel]`), and their interface is `mfbp<id>` like the others', `awg`'s excepted: BackPack takes no other name than `bpawg<id>` for it.
- `identity.go` derives what the ends share from the secret: `derive(token, purpose, n)` is HKDF-SHA256 with a fixed salt. The certificate is ECDSA P-256 signed deterministically, with fixed dates, so it is byte for byte the same on both servers; the client end trusts its own copy of it. `native`'s certificate names the address the client end dials.
- `helpers.go`: `helperPins`, `ensure` (says whether a program can run and starts its download in the background, tried again after ten minutes or when a file appears), `installFrom` (checks, unpacks beside, moves in place whole). An end that waits is in state error with what to do. `ServeRelayHelpers` streams archives to managed relays.
- State of a 2.1 end comes from its status socket (`{"op":"status"}`), not from a snapshot file. A tunnel that is down says BackPack's last error, when that is under a minute old. A client end's ports are not reported up before the second tunnel is linked.
- `upgrade.go`: `UpgradeV2(end, publicAddr)` gives the end on 2.1 and what changes: `protocol`, `noInterface`, `sharedBuffers`, `newToken`. A relay request that got no answer of the relay's is a `relaySilence`, after which `pushBack` returns the relay to its old end. API: `GET /tunnels/engines`, `POST /tunnels/helpers/install` (both reachable with a relay's token), `GET /tunnels/upgrades`, `POST /tunnels/upgrade {ids}` (all when empty).
- BackPack listens for `pck` only at the source address of the default route. A server reached at another address cannot be the listening side; `sni` can, with that address in the tunnel (`localAddr`, written as `pck_interface`).
- A UDP probe that got no answer looks whether the route now gives another source address and moves its socket there. It is opened before BackPack has made the interface and kept the default route's address, so a layer-3 BackPack tunnel could say of UDP that it was dead until the panel restarted.
- `peerAddr` is the other server's address where the tunnel itself does not name it (the listening end). `openPeersLocked` in the manager opens the tunnel port, and ICMP for `xdi`, to that address alone, owner `tp<id>` in `egress`. Tunnels saved before have none, and nothing is opened for them.
- `Tunnel.craftedPort` and `clearCraftedRules`: rules tagged `backpack-` that name the tunnel port are deleted from filter, raw and mangle when a `pck` or `sni` end stops. `Tunnel.linkAddress` is the MAC of a TAP kind; it is not part of the link's fingerprint.
- `tunnel.SameLink`: a save is refused when the kernel already holds a link of that kind between the same addresses and with the same key.
- State: every protocol a tunnel carries is probed on its own every two seconds over a window of thirty echoes (down after three lost in a row, degraded above 20 % loss or 800 ms), and `TunnelStatus.paths` reports each one's state, latency, loss and samples; `state`, `latencyMs` and `loss` are the best working path, so an end that still carries one protocol is up. Every panel runs an echo on `tunnel.HealthPort` (61990, TCP and UDP), bound only to 127.0.0.1 (when it has a reverse client end) and to its tunnel addresses (`IP_FREEBIND`), answering only loopback and its tunnel subnets, at most 100 answers a second and 32 connections, 256 bytes each; an INPUT accept tagged `manifold:tunnelhealth` lets the far tunnel addresses reach it past ufw. An end with an interface probes ICMP, TCP and UDP to the peer's tunnel address. A reverse relay end gets one more BackPack mapping, `127.77.<id>:61990=127.0.0.1:61990` (BackPack 1.8.5 binds a listen address given before the port), and probes TCP through it (not over the `udp` transport, which forwards UDP only) and UDP when the end forwards UDP (`accept_udp`, which BackPack applies to every mapping); one UDP socket per prober keeps it one BackPack flow, and the TCP probe finds its echo behind a PROXY protocol header. While the control channel is up, the end is judged by those paths; when none ever answered it is degraded with a note (the client end may run an older panel). A reverse client end has no path of its own and goes by its control channel; the page shows the relay end's paths read through `GET /tunnels/relays/:id/tunnels` when this panel manages the relay. A path that never answered while another did is named in `error`. Bytes come from the interface or the snapshot. The port is reserved against tunnel forwards and against local inbounds on loopback or every address.
- Pairing: `tunnel.Mirror` swaps the sides (role, tunnel addresses, the remote address), and a pairing code is that end as base64url JSON under `manifold-tunnel://`. A relay in `tunnel_relays` is a panel URL and a tunnel-scoped token, sealed like node tokens; the panel imports the mirrored end there on every save and withdraws it on delete, and `POST /tunnels/resync` sends every relayed tunnel again.
- A save is refused when a port it listens on belongs to another tunnel, an enabled inbound of this server (not of a node), SSH or the panel, or when its tunnel subnet overlaps another tunnel's. BackPack's own limits (1024 ports a range, 4096 in all) are refused at save, not at its start.
- Ports (0.26): the form takes each direction as one list (`443, 2053-2096/both, 51820/udp, 8443:443, esp`), read by `tunnel.ParsePortList` and by its twin `frontend/src/pages/tunnels/portList.ts`, both held to `internal/tunnel/testdata/port-lists.json` (error texts included, the form's through en-US). The stored rows (`PortForward`) are unchanged. `POST /tunnels/check` parses the lists and runs every check a save makes, without saving, and the form shows its answer while it is open; `GET /tunnels/inboundPorts` (staff) lists this server's inbounds with the ports a tunnel forwards for each (L2TP: UDP 500, 4500 and ESP; Xray by stream network; OpenVPN by its proto), which the form adds by protocol beside common sets.
- Checked in 0.26, protocol by protocol: kernel links get their MTU from the uplink less the exact encapsulation (GRE 4/+4 key, TAP 14, ip6gre's 8-byte encapsulation limit), TCP over forwarded ports is MSS-clamped both ways (`clamp_mss`, `rt mtu`) on every forward and group table, `rp_filter` is loose on a client end that keeps users' addresses, and forwarding is turned on for the family the ports go in: before, an IPv6 tunnel address (SIT, or IPv6 inside GRE) never enabled IPv6 forwarding nor got ip6tables FORWARD accepts; now it does, and interfaces with `accept_ra` 1 get 2 first so the host keeps its RA route. Conntrack entries for forwarded UDP ports and ESP made before the forward (a client that kept sending, after a reboot or a new tunnel on a busy relay) never get the DNAT while their own packets keep them alive; they are dropped when the forward is applied (`egress.forgetUnforwarded`, only entries no DNAT touched). BackPack: the panel writes `skip_optz`, `nodelay`, `web_port = 0` and leaves BackPack's defaults for keepalive (75 s), heartbeat (40 s, ≤10 s on the control channel), `channel_size` (2048), mux and the sniffer (off); layer 3 clamps MSS itself (`mss_clamp` automatic) and measures its MTU (`auto_mtu`); listeners on `0.0.0.0` are dual-stack in Go wherever the host has IPv6. Restarts back off 5 s per exit up to a minute, reset after a minute up.
- Forwards of a kernel link: table `manifold_tf<id>` (`internal/egress/forward.go`), written by `table.install`: chain `prerouting` (`iifname != dev fib daddr type local jump to_target`), `to_target` with one DNAT per port, `postrouting`, `clamp_mss`, and `count_routed` → `count_bytes`, which adds up bytes per forward and direction in named counters `f_<proto>_<low>_<high>_<up|down>`. A range sent to other ports is a port map (4096 ports at most). The names of the counters also tell the next change which ports there were, so connections of a removed port are cut after a restart too. `manifold_th<id>` at the far end sends ports named for another machine on to it (`ApplyOnward`), masqueraded; with users' addresses kept the replies of that machine are marked as the host's own are. `manifold_tc<id>` only counts the ports BackPack itself listens on. Chain `stays_inside` (hook forward) of this table and of a group's drops what is headed for the far end and would leave by another device (`ip daddr <far end> oifname != <device> drop`); for a member without an interface, every routed packet to its group address.
- `Manager.Reconcile` reads which tables and accepts are there (`egress.Look`) and writes what is missing. A remade link has its reply route written again. `egress.Look` lists tables, FORWARD and INPUT. `InstallBalance` writes a group's rules and returns the cutting of connections (`settle`), which `ReconcileGroups` runs after it let go of the manager's lock; its callers take turns (`reconcileMu`).
- `PortForward` has `host`, `note` and `off`. `Tunnel.Exposed()` and everything that renders leave out what is off; `Tunnel.Holds()` lists ports with their protocols for the conflict check, with every port of a BackPack tunnel taken for UDP once one needs it. Lists are typed as before, plus `443:192.168.10.5:80` and a leading `!` for off. `normalizeForwards` lives in `forwards.go` and takes the tunnel's settings. A code with a host is pairing version 3.
- `GET /tunnels/groups/status` and `GET /tunnels/relays/:id/groups` report the groups as the server that runs them sees them; `POST /tunnels/groups/drain/:id` empties a member (`groups/cut` is its last step on a relay). `GET /tunnels/ports/:id` lists a tunnel's ports with bytes and connections, `POST /tunnels/ports/:id/check` also tries them. The connection table is read at most every 4 s, only while somebody asks.
- Port conflicts (`tunnel_conflict.go`): a port is a number and a protocol. Holders are tunnels, groups, inbounds, the panel, the subscription server, SSH, the health check, IPsec and any program that listens (`/proc/net`), and the answer offers a free port near it. With a relay, `POST /tunnels/import/check` asks the relay before the save. `Tunnel.Holds()` is the only list of ports an end takes, chameleon's own and the return tunnel's among them. `tunnel.SameLink` answers for the panel's links and for those BackPack makes of the kernel's (`Tunnel.link()`); a tunnel test asks it on both servers before an end is made (`linkInUse`), and `tunnelPortFree` wants a port free over TCP and UDP both.
- Groups (0.12.0): `tunnel_groups` joins 2 to 16 relay ends with an interface, or BackPack reverse relay ends, under shared forwards, in `manifold_tg<id>`. A reverse end has no device: it listens for its groups' ports (same port, target `127.0.0.1:<target>` on the client end) on its own address `169.254.(64+id/256).(id%256)` of the panel's dummy interface `mfgroups`, link-local so DNAT reaches it without `route_localnet`, and the group's map mixes `peer . port` and `address . port` entries (`egress.Target.Local`), with an INPUT accept for that address; its BackPack restarts only when its groups' ports change. ESP, and TCP over the `udp` transport, are refused for reverse members. A group judges each member by the paths of the protocols it forwards. A member cannot be deleted while a group lists it. Since 0.24.0 a group with `relay_id` is placed on that managed relay: its members are this panel's client ends of that relay's tunnels, it is not run here, and `POST /tunnels/groups/import` (tunnel scope) sends it with the members as pair ids and its own `pair_id`; the relay maps them to its ends and runs it as its own, and checks its ports. `groups/withdraw` removes it, and Resync sends the groups after the tunnels.
- Groups since 0.28.0: table `manifold_tg<id>` holds every member that may have connections, used now or not. `to_members` sends each protocol to `pick_<proto>`, which goes to `m<tunnel>_<proto>` by `numgen` over smooth weighted turns or by `jhash` with a fixed seed over 1024 slots; that chain counts the connection and has the DNAT of each port. `group_run.go` keeps a standing per member and protocol, chooses (members, then backups, at each of: up, recovering, degraded, not measured, silent; a draining one only when nothing else answers), writes when the choice moves, logs the last 50 switches with their reason in memory, and lets go of connections on tunnels that died. A panel that just started leaves the rules it finds for up to 10 s, until its first echoes are back. `group_weight.go` works out measured weights. `Manager.Changed` wakes the loop on every change of a path's state or exit of a BackPack process; the timer is 3 s. `groupPorts` gives a reverse or `pck` end's mappings one port at a time, with the protocols the group needs; BackPack 2 opens and the panel probes exactly those. `CanServeGroup` holds a group to 4096 ports for one BackPack tunnel, its own and the health check's counted.

### 4.9 Manifold Relay, the tunnel edition (built, 0.5.0; its own product in 0.14.0)

- Since 0.14.0 the installer asks Manifold or Manifold Relay on a first install from a terminal (`--edition full|relay` otherwise), and a relay downloads `manifold-relay-linux-<arch>`: the program, BackPack and the scripts. A relay's pages say Manifold Relay and its overview is its own (below); its `manifold` menu is its own table; `manifold tunnel list|import` and `manifold relay-token` serve a relay run over SSH alone. `tunnel.Manager.Check` measures an end from outside the panel's process (link, BackPack process and snapshot, three echoes).
- `MANIFOLD_EDITION=tunnel` in `/etc/default/manifold`, set by `install.sh --edition relay` (or the old `tunnel`) and kept on update. `config.IsTunnelEdition` makes the panel start only the tunnel job and housekeeping, keeps the subscription server off, and tells the page through `window.X_UI_EDITION`; the sidebar and command palette then list the overview, tunnels, settings and API only.
- The installer installs `nftables`, `iptables` and `iproute2` for it and none of the VPN engines.
- Overview: the tunnel edition routes `/` to `pages/relay/RelayOverviewPage` (chosen in `panelRoutes.tsx`; the full panel's `IndexPage` is not loaded). It draws a live SVG graph: the relay in the middle, one node per other server (the address an end dials, else the one that dialled in), one edge per end with its kind or transport, coloured by state from the theme's status colours (an up end with a path down or degraded shows degraded, with a dot per path on its label and the breakdown, such as "UDP 42 ms · TCP down", in its tooltip and in the alerts), as thick as its throughput (log scale), with a moving dash while it carries traffic; each group rings its servers in a colour of its own (dashed for a server it holds only as a backup), joins neighbouring ones with a band, and is named under the graph with its mode and how many members carry its ports. Sentences follow the language's direction (Persian and Arabic read right to left inside the left-to-right panel), and on a phone the alerts come right after the graph. An edge or node opens a drawer (settings, quality, each path through `TunnelQuality`, rate, bytes, time in state, the end's ports; enable, pairing code, edit). Beside it: key figures, the server's vitals (the status API), alerts (ends down, degraded or connecting, CPU/memory/disk over 80 %, the latest state changes), charts of throughput, latency and loss per end or for all over 5 minutes or an hour, a port map (forwards, group ports and the ports BackPack ends listen on), quick actions (add, import a code, the tunnel test in a drawer, a new tunnel-scope relay token with the relay's URL, resync when it manages relays) and, with no tunnels, the pairing steps.
- History: `service.SampleTunnelHistory` records every end's `tunnel.TunnelStatus` (its paths without their echo windows) each 3 s from the tunnel job's start, in memory: 100 samples (5 min) and one per 30 s for an hour, plus the last 100 state changes at the time the manager saw them. `GET /tunnels/history?span=5m|1h` serves it (the hour ends with the newest fine sample); the page turns byte counters into rates per interval, so an hour's point is that interval's mean.

### 4.21 Tunnel test (built, 0.22.0; rebuilt in 0.28.0)

- A link (`manifold-tunnel-test://`, base64url JSON) carries the panel URL, a SHA-256 pin of its certificate, a 256-bit credential, the maker's side and addresses, the first of 129 ports (`BenchPortSpan`), an expiry, the version of the test and whether its maker allows creating tunnels (`allow`). `TunnelBenchService` holds one link or one run per server; `checkAPIAuth` matches the credential in memory as scope `tunnel-bench`, allowed only `POST /tunnels/bench/peer/:op`.
- The importing panel (driver) says hello with `BenchProto` and a hash of its catalogue's keys; a different one is refused with both versions (`ErrBenchVersion`, `errorCode` "version"). The other (host) picks tunnel addresses neither uses, opens its firewall and, as the origin, the answering port. After that the driver has two operations: `end` starts or stops the host's end of a candidate, named by its key and settings, and `task` has the relay do one piece of work and is polled. Kinds of task (`tunnel.BenchTask`): helpers, load, path, await, measure, sustain, idle, reconnect. The host ends the test after 90 seconds without a call.
- Stages (`service/tunnel_bench_stages.go`):
  1. path: helper programs are fetched, both hosts are sampled for other load, and `ProbeBenchPath` looks at the bare path. `DiagnoseBench` turns it into findings: clean, loss, perFlow, udpBlocked, tcpBlocked, narrowMtu, cutsFlows, slowsFlows, unsteady.
  2. screen: a short look at every candidate. Four are brought up side by side and one is measured; what waits only connects. Those that failed are tried once more at the end, except UDP kinds on a path without UDP.
     On a path that cuts or slows flows, `holdLooks` then holds the best candidate of each `BenchLook`.
  3. tune: `TuningSteps` gives what the findings call for; each is measured in turn with what the candidate had, twice, and `BenchBeats` decides.
  4. full: the best overall and the best two for TCP and for UDP, in interleaved rounds. After each round those more than 25 points behind in every ranking drop out. A tie at the top gets another round.
  5. hold: long flow (paced at 70 % of what the tunnel carried), idle connection, restart of the driver's end. Whatever ends up first has been held, and what lasted after a short look is measured in full. When nothing held has lasted, the looks not tried yet are held, then `hideCut` holds the two best encrypted. `affords` keeps all of this within the stated volume and twice the stated time.
- Ranking (`tunnel/bench_rank.go`): `MergeBenchRounds`, `CalibrateBench` (short looks to the scale of full rounds), `AssumeBenchHolds` (a row not held shares the fate of its look), `RankBench` (TCP: rate 50, latency 15, queueing under load 10, steadiness 25; UDP: rate 50, latency 15, steadiness 35; overall 60 % TCP and 40 % UDP; `kept()` takes away for cuts, slowing, dead idle connections, spread, failed rounds and a slow way back), `SettleBench` (`BenchTie` 2 points; nothing estimated above the best measured row), `SortBench`. `CarriesIPv6Only` (SIT) leaves a row 40 %.
- Measuring: a rate is read over the later half of a phase (`rateMeter.settled`), and what arrives after the phase is not counted. Uploads are reported by the origin when the phase ends on its side. UDP is offered to every tunnel at the rate the path carries, at most four times what its TCP did.
- Create: `POST /tunnels/bench/create` takes a report's id, a result's key, a name, forwards and who makes the other end. `relay` saves the tunnel for a managed relay as the form does. `link` asks the test's other server by `peer/setup` with the candidate, its settings, ports and networks used here; it answers with a place free on both (`fromPool`, or it is taken back), and `peer/undo` takes the end back when this side then fails. `withinLeave` is what the maker refuses. `code` answers with the pairing code. `GET /tunnels/bench/created/:id` says how both ends do, over `peer/created` or the managed relay. Either server can create, from the last test or from the history.
- Clean-up: links `mfx<slot>` with the alias `manifold-tunnel-test:<pair id>`, BackPack from `bin/tunnel-test`, firewall accepts tagged `manifold:bench`. `RemoveBenchLeftovers` and `egress.CloseInput` run when the tunnel job starts: BackPack processes first (`reapOrphans` waits for them), then the packet filter rules of the ports their configurations name, links and files. The other server of a test ends its side after 90 seconds without a call. When the report cannot cross the path, the other server is told in a call that fits one packet.
- Reports are kept in `tunnel_benches` on both servers. Reports from before 0.28 have no `proto`, `path` or addresses; they still open, and a tunnel can be created from them with the pairing code or a managed relay.
- `BenchCatalogue`: the kernel links, every reverse transport of 2.1, and its direct carriers with each side that may dial, `spoof` left out; 129 ports and 64 slots. 1.8.5 is no longer tested. A candidate names its `engine`.

### 4.22 Routing rules for OpenVPN, WireGuard and L2TP (built, 0.24.0)

- A rule in the Xray template whose `inboundTag` names a local, enabled native inbound gets `~route~<tag>` added beside it, and Xray gets an inbound of that tag: `dokodemo-door` on `127.0.0.1` from port 62300 (past every port an inbound or the config already uses), `followRedirect`, `sockopt.tproxy`, sniffing with `routeOnly`. The proxy's tag differs from the inbound's because the engine already books the inbound's traffic under its tag.
- `egress.ApplySteers` writes `inet manifold_steer`: in prerouting, TCP and UDP from a WireGuard interface or an OpenVPN or L2TP subnet, to anything but a local, broadcast or multicast address, go `tproxy ip to 127.0.0.1:<port>` with mark `0x4d520000`; `ip rule pref 9900 fwmark 0x4d520000 lookup 19900` and a `local 0.0.0.0/0 dev lo` route there deliver them. ICMP and other protocols keep the engine's NAT.
- `XrayService.SyncNativeRouting` (every 5 s and after each start, stop or hot apply) derives the steers from the running core's own config, so traffic is steered only to ports Xray listens on, and to none while it is stopped. `manifold uninstall` removes the table, rule and route.
- The speed limit polices tunnel addresses and ppp interfaces in the input and output hooks too, since steered traffic ends at Xray's sockets instead of passing forward.
- Open: IPv6 inside the tunnel is not steered; a native inbound on a node is steered only by that node's own template.

### 4.23 Panel look (built, 2026-12)

- One identity for every page: lapis surfaces with a firouzeh (turquoise) accent and saffron as its counterpart. The values live in `frontend/src/theme/brand.ts`; `buildAntdThemeConfig` (`useTheme.tsx`) turns them into Ant Design tokens for light, dark and ultra-dark, and `src/styles/theme.css` mirrors them as `--mf-*` variables for what CSS draws itself. Every panel page (a layout that holds the sidebar) gets its background, gutter and card styling from `page-shell.css` and `page-cards.css`, so a new page needs no theme rules of its own.
- The sidebar groups pages by section, folds to a 72px rail, marks the active page with a bar on its leading edge and ends with the account (name, tier, account dialog, sign-out) and an edition and version badge. `PanelLayout` adds a skip-to-content button.
- The full edition's overview opens with who is online and the running services by protocol (`pages/index/protocolMix.ts` over the slim inbound list, shown as a bar and a table), the user and traffic counts beside it, then the machine's vitals in one card. A protocol keeps its colour everywhere; protocols past the eight colour slots share an "other" row that names them.
- CSS is built for browsers with `color-mix()` and `:has()` (`build.cssTarget`); lowered for es2020, logical properties became `:lang(fa|ar)` rules that mirrored parts of the LTR page for Persian and Arabic.
- Persian and Arabic run right to left: `i18n/direction.ts` sets `lang` and `dir` on the document from the language (live, on i18next's `languageChanged`) and `AntdRootConfig` passes the same direction to Ant Design, which every page's provider inherits. The sidebar and its drawer sit on the right, charts keep a left-to-right time axis, and figures, sizes, addresses and ports stay left to right inside Persian lines (`<bdi dir="ltr">`, inputs with `unicode-bidi: plaintext`, `code` isolated).

### 4.10 Full backup and restore (built, 0.5.0)

- `GET /server/getFullBackup`: `manifest.json`, `database.db` and `files/<absolute path>` for every regular file of at most 1 MiB that the web and subscription certificate settings, the Xray template or an inbound's settings name under a certificate or key field.
- `POST /server/inspectBackup` unpacks it beside the database, refusing entries it did not write and files whose checksum differs, reads the backup's database read-only and reports: each address users' configs carry (host rows, external proxies, a custom share address, a listen address, else the subscription or web domain, else the old public IP) as same server, through a relay, breaks, or a domain that already leads here, still leads to the old server, or leads elsewhere; each tunnel's action (resync for a managed relay, a new pairing code where the other end names this server's old address, none otherwise); listen addresses and tunnel bind addresses this machine lacks; ports another program holds; missing engine programs; a newer panel version or another edition.
- `POST /server/restoreBackup` writes the files (a different file already there is kept as `.before-restore`), imports the database keeping this machine's panel port, path and certificate unless told otherwise, clears listen and tunnel bind addresses this machine lacks, optionally replaces the old IP with this one's in hosts, share addresses, external proxies and subscription URLs, resends relayed tunnels, and restarts the panel.
- OpenVPN, WireGuard and L2TP keep everything in the database: an OpenVPN inbound's CA, server certificate and key and tls-crypt key, a WireGuard inbound's private key and its peers' keys, pre-shared keys and addresses (`clients.wg_*`), the L2TP pre-shared key and every login are in `inbounds.settings` and `clients`. `server.conf` and its keys under `bin/openvpn/<id>/`, `/etc/wireguard/<iface>.conf` and the xl2tpd and swanctl files are written again from it by each engine's job, so a backup carries no engine file and a restored server serves the same keys. A PostgreSQL panel puts its data in the backup as a SQLite file copied table by table (`migrationModels`); a restore onto PostgreSQL copies it back in one transaction.
- A node's inbound runs on the node: the check asks this server for none of its programs, ports or addresses, and the restore leaves its listen address alone. A port is probed on each transport the inbound uses (an OpenVPN inbound on UDP unless set to TCP).
- The adaptation to this machine runs on the imported database before Xray starts from it. When the import fails, the files the restore wrote are put back as they were; once the database is in, the panel restarts even when something after it failed, and the report says `restored`.
- `manifold backup restore` runs with the panel stopped and starts nothing (no Xray, no tunnel); it resends relayed tunnels itself and leaves the rest to the panel's start.

### 4.11 Speed limit (built, 0.7.0)

- `clients.speed_limit` (Mbps, each direction, 0 unlimited), on plans too, carried to nodes inside inbound settings so each host polices its own traffic.
- Xray: `injectSpeedLimits` runs last in `GetXrayConfig`; copies are `~speed~<id>~<tag>`, hops `~speed~<id>~via~<tag>` dialing the loopback inbound `~speed~in~<tag>` (from port 63500). Under `IPIfNonMatch` the user's catch-all matches only resolved addresses, so the second pass still happens. A routing script switches Xray limiting off. Copied outbounds' traffic is booked under the outbound they copy; hop traffic is counted once by the real target.
- nft: the output hook copies the mark to the connection and polices what the socket sends; the input hook polices the replies; the forward hook polices tunnel addresses and ppp interfaces. The burst is half a second of the rate and never under 128 KiB, the largest GSO packet.
- The job applies the table every 5 seconds, and at once when an OpenVPN or L2TP session comes up or goes away; a table removed from outside is installed again within a minute.
- `SpeedService.routeLimitedUsers` keeps the limited users the core was last configured for, by email and inbound, and reconciles the core through its API when one is missing. A change of rate touches nftables alone.
- Addresses are compared through an index by prefix length. A sync that changes nothing takes 3 ms of the table's part with 5,000 limited users (it took 290 ms) and about 35 ms to read users and inbounds.

### 4.12 Subscriptions (built, 0.8.0)

- Domain plan: `subDomains` (one per line, `*.` for a host per user), a reseller's `users.sub_domain`, and a wildcard in `subURI` behind a CDN. `LoadSubHostPlan` builds the links; the subscription server's host check accepts every host of the plan and rereads it every 30 seconds.
- Formats: raw, Xray JSON, Clash/Mihomo, and sing-box 1.12 (`internal/sub/singbox_service.go`), each with its own path and User-Agent auto-detection on the main link; sing-box is tried before Clash.
- Page themes: `subTheme` is `builtin:<name>`, `installed:<name>` or empty for the panel's page; `subThemeDir` (a folder of the admin's own) overrides it. The page and its files are served at `<subscription>/theme/<file>`; the page source and hidden files never are. `internal/subtheme` holds the helpers (`t`, `qr`, `bytes`, `b64`, `dataURI`, `default`, `percent`), the catalogue client and the installer.
- Bodies hold proxies only (`internal/sub/proxy_only_body.go`): `forBody` skips an inbound whose protocol `leavesOut`, before links, JSON, Clash or sing-box are built, and `nameSet` takes the left-out names from groups, selectors and rules of the panel's and of remote templates. External links and external subscriptions of a client pass the same filter by scheme. `bodyOptions` reads `subWireguardUserAgentRegex`; `forPanel` is the outbound subscription. An empty result becomes one placeholder (`subVpnOnlyTemplate`, address 127.0.0.1 port 1). The HTML page, `<sub>/wireguard`, `<sub>/openvpn`, the app API and the panel API (`subLinks`, `subEntries`) are not bodies and still carry everything.

### 4.13 Nodes (built, 0.9.0)

- `nodes.traffic_multiplier` scales the deltas `setRemoteTrafficLocked` charges to quotas and resellers; `client_usage` keeps raw bytes.
- `nodes.usage_*` hold a weekly, monthly or yearly cap; `NodeUsageLimitJob` (every minute) sums the node's daily usage rows since the period's first day and stops or resumes its inbounds, remembered in `usage_stopped_inbounds`.
- `node_healths` holds a five-minute sample per enabled node (`NodeHealthJob`), kept 90 days; `/nodes/stats/:id` cuts a window into availability stretches and load points and adds per-user usage.
- `/nodes/logs/:id` reads the node panel's log through `Remote.FetchLogs`; the node-sync scope may call `/server/logs/:count`.
- `nodes.proxy_url` (http, https, socks5) or `nodes.outbound_tag` decides how the panel reaches a node, through `runtime.ProxyURLFor`, for the probe, every `Remote` call and the certificate fetch. (0.17.0)
- `inbounds.link_group` ties copies of one inbound on several hosts. `DeployToNodes` adds a copy per host with the source's settings and users; the update handler carries an edit to the others with `UpdateLinkedCopies`, each keeping its host, tag, traffic, users, switch and share address; `LinkedIDs` widens a create, attach or detach to every copy before an account's inbound list narrows it. (0.17.0)
- `internal/nodessh` reads host keys and runs scripts over SSH; `NodeService.StartInstall` runs `install.sh` with flags, a self-signed certificate, `manifold cert`, `manifold setting -port -webBasePath` and a node-admin token, as a polled job.
- A node needs this version to report its users' speeds; before that the master shows its inbounds' speeds from the five-second node sync, whose engines book every ten seconds, so they follow a start within about 15 s and a stop within about 20 s.

### 4.14 Shared ports (built, 0.9.0)

- `ingress_listeners` (routes as JSON); `IngressService.Apply` binds every enabled row at start and on each save, and swaps routes in place without rebinding.
- Port checks run both ways: a shared port refuses a local TCP inbound's, the panel's or the subscription server's port, and `checkPortConflictTx` refuses an inbound on a shared port.
- PROXY protocol v1 and v2 per route, for targets that should see the client address.

### 4.20 App API (built, 0.15.0)

- `POST <subscription path><subid>/app/v1/login` takes `username` (a client email of that subId, any case) and the device (`deviceId` of 6 to 128 characters, name, system, app version), passes the device through `EnforceHwidForSubID` and stores an `app_sessions` row: sub id, email, the device's HWID hash and the SHA-256 of a 32-byte token. A device has one session; logging in again replaces it. Failures are limited per address and link by `internal/util/loginlimit` (5 in 5 minutes, then 15 minutes), the panel login's limiter, with the address from `internal/web/clientip`.
- `GET .../app/v1/profile` with `Authorization: Bearer` and `X-HWID` checks the token, the device, that the email still has that subId and that app access is on, and runs the HWID gate again, so a device trimmed off a lowered limit is refused. It answers the account (usage, expiry, device limit and count), the subscription's title, support link and announcement, the locations it uses, and one config per entry of `subLinks` rendered as for the subscription page (OpenVPN and L2TP included), each with its location and, when `link.ParseLink` can read it, the Xray outbound.
- `locations` are the places the app offers (name, ISO country code, city, IANA timezone, sort order); `location_inbounds` links each inbound to at most one of them, on any protocol and server, and `deleteInboundRow` drops a deleted inbound's link. A config's `locationId` is its inbound's location, absent when the inbound serves none. The profile names the locations without the panel's inbound ids. 0.16.0 turned each node-keyed row of the old `app_locations` into a location holding that server's inbounds. Removing a device (`DeleteClientHwid`, `ClearClientHwids`, the sub id going away) deletes its sessions.
- The routes hang under every subscription path group; `appEnable` (off by default) is read on every request, so switching it needs no restart.
- 0.18.0: `app_notices` (text, level `info` / `warning` / `critical`, time) is managed under `/panel/api/app/notices` and the profile carries the 50 newest, newest first; the app shows warning and critical as banners. The profile renders OpenVPN with the login even when the inbound sets `promptCredentials`, since the app is signed in and has no password to ask for.
- 0.24.0: `POST .../app/v1/report` files an `app_reports` row under the session: the user's message (4000 characters), the app's log (3 MB; the JSON comes gzipped and is capped at 3 MB on the wire and 4 MB unpacked), the device, and the email and `tg_id` of the account at that time. Five per device and ten per subscription an hour (a plan without a device limit signs in any number of device ids); the newest 500 kept while their logs sum to at most 200 MB. `/panel/api/app/reports` lists them without logs for staff, opens one, marks it seen and deletes it; Settings → App reports searches them, and a user's information window lists that user's.

### 4.19 Addons (groundwork, 0.12.0)

- An addon is a manifest (`addons` row): id, name, version, the permissions it needs, the events it hears, a webhook URL and a link to its own UI. Installing creates an admin-scope API token bound to the installing account and narrowed to those permissions (refused when the account lacks one), and a webhook for those events; the plaintext token and signing secret are returned once.
- The contract an addon programs against is the panel's API (`/panel/api/openapi.json`) and the webhook payload of 4.7, nothing addon-specific. Mirza Bot is meant to be the first.

### 4.18 Importers (built, 0.11.0)

- `internal/importer` reads Marzban, PasarGuard, Marzneshin, 3x-ui/x-ui and s-ui from their SQLite file (recognised by tables and columns, read-only), Hiddify from its JSON backup, Marzban/PasarGuard and Remnawave over their APIs, into one `User` shape with a credential per protocol.
- The panel holds a read source for 30 minutes as a preview; apply builds one client per user, attaches it to the inbounds picked for the protocols it has, and creates them through the normal client import (traffic carried over).
- `sub_aliases` maps old link paths to a sub id; `legacy_sub_secrets` holds Marzban/PasarGuard signing secrets. A subscription request for an unknown id is resolved through them before any handler runs; a `"token:"` alias is only reachable through a token that verifies and is not older than the user's revocation.

### 4.17 Certificate store (built, 0.11.0)

- `internal/certstore`: an ACME client on `golang.org/x/crypto/acme` with HTTP-01, TLS-ALPN-01 and DNS-01 solvers, and DNS providers for Cloudflare and ArvanCloud. `internal/certstore/acmetest` is a CA for tests that checks each challenge for real (an HTTP fetch, an `acme-tls/1` handshake, the TXT record).
- `certificates`: domains, challenge, provider token, account key and the PEMs (secrets never leave the API). Files under `<data dir>/certs/<name>/`; `CertRenewJob` every six hours renews in the last third of a certificate's life (at most 30 days), retries a failure after 12 hours. An IP address is ordered as an `ip` identifier under the `shortlived` profile (0.13.0).
- `manifold cert issue` (0.13.0) saves an HTTP-01 or DNS-01 entry, issues it synchronously (`CertificateService.IssueForPanel`) and points the panel at its files, for a panel whose pages cannot be reached.
- A renewal writes the files, asks Xray to restart when an inbound's stream settings name the folder, and copies the pair to the certificate's nodes through `Remote.PutCertificate` (`POST /certs/put`, in the node-sync scope). The panel's own listener reads its certificate through `GetCertificate` and loads the files again when they change.

### 4.16 Monitoring (built, 0.10.0)

- `GET /panel/api/metrics`: the Prometheus text format, written by `internal/metrics` (no client library: the panel only exposes gauges and counters it already holds). It is an API route, so a scoped token with `stats:read` scrapes it; per-user series only with `?users=1`.
- `GET /panel/api/server/summary` feeds the overview's business tiles from the same counts.
- `manifold/grafana/manifold.json`; a test reads every metric name its panels use and fails when the scrape no longer has it.

### 4.15 Scheduled backups (built, 0.10.0)

- `backup_targets` rows: kind, interval, retention, connection fields, write-only secrets. `BackupJob` (every 10 minutes) runs the due ones one at a time.
- Retention deletes only names the panel writes (`manifold-backup-<host>-<UTC stamp>.tar.gz[.enc]`), oldest first.
- Restore and inspect accept a `passphrase` form field; `manifold backup decrypt|restore` does the same on the command line.
- A target stores the full backup of 4.10, and so does the Telegram bot (its button and its schedule): one `manifold-backup-<host>-<UTC stamp>.tar.gz` whose caption names the host, version, time, inbounds per protocol and clients (counted into the manifest). A backup over the Bot API's 50 MB upload limit is not sent; each admin is told its size and where to get it. The bot used to send the database alone and Xray's `config.json`, which lists no OpenVPN, WireGuard or L2TP inbound, and on PostgreSQL a `pg_dump` archive a SQLite panel cannot import. The Discord report (when its backup is on) and its backup command send the same archive in a message of its own, whose embed carries the version, clients and inbounds per protocol; Discord refusing it as too large (413) is answered with a message giving its size. The overview's "Back up database" is still the database alone.
- With node-token encryption on (`NODE_TOKEN_ENCRYPTION` migration or required), node, relay and PIA tokens are stored sealed with a key outside the database. The full backup then carries the keyring as a file (the key file, or one made from `XUI_NODE_TOKEN_KEY`) and the mode in the manifest; a restore writes it to this panel's key file path, switches the running panel's codec to it and sets `NODE_TOKEN_ENCRYPTION` in the service's environment file.

### 4.24 Seats: the user limit (built, 0.23.0; judged by signs of life in 0.28.0)

- `internal/seats` holds one ledger per server. A seat has a protocol, an inbound, the device where the protocol names one, the public address, when it was taken and when it was last heard. `Request` is a login that can wait, `Claim` a WireGuard knock that cannot, `Take` a connection that is there already.
- A contest ends with a seat that is dead or with all of them proven alive. Dead is: silent for 25 s where a device reports by itself, 22 s without an answer to a question, 12 s without one from a device whose system answered at once before, 36 s after it stopped answering. Alive is a sign of life after the contest began.
- Across servers the master coordinates: `POST /seats/sync` carries what each account holds elsewhere, what to cut, and which accounts are contested, and brings back seats, ages and claims. Times travel as ages, so the servers need no common clock. An older node answers its seats alone and is counted as before.
- `GET /clients/limits/:email` gathers limits, usage, sessions and refusals from this server and from the nodes that serve the client over OpenVPN, L2TP or WireGuard, in parallel and with 5 s each; a node that does not answer is named. `POST /clients/disconnect/:email` ends one session on the server it is on. Resellers reach both for their own users only. A node serves them as `GET /seats/account/:email` and `POST /seats/end/:email` under the node-sync scope.
- `Request` puts the newest login of a device or address before its older ones; `Withdraw` takes out one whose client hung up. A seat never heard since it was given, and unanswered for 3 s, goes to the next login of the same origin. L2TP logins carry the `ipparam` that xl2tpd gives pppd. A link that comes up takes the first of its account's logins whose seat still exists.

### 4.25 Quota, expiry and switching off (built, 0.28.0)

- `QuotaWatchJob` (2 s) adds up what the engines have not billed yet and collects an account's traffic as soon as its quota is spent. While Xray is down its limits are still checked, so an account shared with OpenVPN or WireGuard is cut.
- `client_cut.go` ends a dropped client's Xray connections by its carriers: an inbound's tag, address and port, and whether it has TCP or hidden (UDP, unix socket) sessions. It needs the core's online statistics. `replaceCore` restarts the core only if it is still the one that dropped the client; a restart the core refuses is tried again after 30 s.
- `endInboundSessions` closes the TCP connections of an inbound that is off or gone; engines beside Xray and UDP inbounds are left out, and an edit that leaves the inbound on closes nothing. A node ends sessions only when the master's push says so.
- A quota is one for every engine: whichever engine carried its last bytes, the sessions on the others end too.

### 4.26 IP limit (built, 0.28.0)

- `check_client_ip_job.go` reads the core's online addresses every 10 s. `TrustedInfrastructure` lists addresses that are never counted. `clientEntries` follows an inbound to its public ports through shared ports and fallbacks. `ip_block.go` keeps four sets in `manifold_iplimit`, IPv4 and IPv6 by TCP and UDP, each entry for ten minutes, looked at in the input hook, and closes the connections. `FirewallSees` compares with the kernel's connections to tell which addresses a block can reach. With the Fail2ban jail installed only the log line is written, and Fail2ban bans for as long as the admin chose.

### 4.27 Live speed (built, 0.28.0)

- `internal/livespeed`: `Counter` (a running total, with the time its engine read it), `Meter` (last six readings per counter, `Window` 4 s, `patience` two missed readings, `keepalive` 200 B/s) and the shapes of the report.
- Every engine has a read-only `LiveCounters()` in its `live.go`: Xray (`QueryStats` without reset, users and inbounds in one call), OpenVPN (the management interface's byte counts, `bytecount 2`), WireGuard (the totals the seat watcher reads every two seconds), L2TP (the ppp interface's statistics), TUIC, MTProto and AmneziaWG (their own totals). None starts a process or touches what billing takes.
- `internal/web/live`: `Sampler` reads all sources side by side, each with its own time limit, so a slow one does not hold the others. Xray is the first source, because TUIC and routed MTProto also pass through it: an inbound counted there is not added twice. `Watch` (a page), `Report` (the API) and `UserTotals` (sorting) keep it running; it stops 15 s after the last.
- Nodes: `Remote.FetchLiveSpeeds` asks `GET /panel/api/server/speeds` of each enabled node, which the `node-sync` scope may call. A node that answers 404 or 403 is older: its inbounds are measured by the totals the node sync stores (`ObserveNodeTotals`), its users have no speed, and it is asked again after five minutes. A node that stops answering loses its speeds after a few seconds.
- The socket: a page sends `{"type":"live","payload":{inbounds,emails,top,engine,nodeId}}` and gets a `live` frame written for it (`Hub.SendTo`). `websocket.Audience` says what an account may be sent: `traffic`, `client_stats`, `inbounds` and `clients` need the inbounds permission and every user; `outbounds`, `notification`, `xray_state` and `invalidate` the inbounds permission; `nodes` and `status` theirs.
- The page side is `frontend/src/api/liveSpeeds.ts`: one store for all pages, which forgets everything after three missed frames, on a lost connection and in a hidden tab, and asks the API every three seconds where the socket cannot connect.
- Direction is the user's: up is what the user sends. Checked for Xray, OpenVPN and WireGuard with transfers of different rates each way.

### 4.28 Xray under the panel (built, 0.28.0)

- **Counters** (`internal/xray/counters.go`) belong to the process and start at zero with it, so the first seconds of a new core are billed. `stopCore` (`service/xray_owed.go`) reads them once more before every stop, restart and shutdown; `GetXrayTraffic` merges what is owed into the next collection, one row per client and tag. `HasXrayTraffic` is true while something is owed, also with the core down.
- **Restart.** `Process.Prepare` writes and checks the new config before the old core stops. A core that dies is started at the pace of `internal/upkeep`.
- **Ending one client** (`service/client_cut.go`). `xray.CloseConnections(ports, peers)` lists the TCP sockets on the inbounds' ports and destroys those of the given peers with `SOCK_DESTROY`, naming each by its cookie. It needs CAP_NET_ADMIN and a kernel with `INET_DIAG_DESTROY`, which every supported distribution has. The stages: the client's recorded addresses, the loopback addresses, all peers of its ports, a restart. After each the core is asked whether the client is online or moves bytes. A client that another inbound still serves is not chased past the ports it lost. While a cut is under way the core may be replaced for another reason; the cut then ends without a restart of its own.
- **At shutdown** the engines stop first, then `StoreStoppedTraffic` of the jobs writes what they handed over.

### 4.29 Engines on the host (built, 0.28.0)

- `internal/upkeep.Tracker`: `Due`, `Failed`, `Started`, `Forget`, `Failures`. Used by OpenVPN, WireGuard, L2TP and the Xray health check. `InboundService.NativeEngines` collects those of the first three, `GET /panel/api/inbounds/engines` returns `failures` (inbound, protocol, reason, next attempt), and the Inbounds page shows a warning with them.
- `manifold tune` (`manifold.sh`): files `/etc/sysctl.d/00-manifold-tune.conf` (values, and `#was` lines for the undo) and `/etc/modules-load.d/manifold-tune.conf` (`nf_conntrack`, so its size can be set at boot). The table's size follows the memory, 65,536 to 1,048,576 entries. `manifold uninstall` undoes it. `manifold doctor` shows how full the connection table is, whether it ever overflowed, a host that is not tuned, and a kernel without `l2tp_ppp`.
- `manifold.service`: `LimitNOFILE`, `TasksMax`, `OOMPolicy`, `After=strongswan`.

### 4.30 Browser inbounds (built, 0.29.0)

- `internal/browserproxy`: one `http.Server` per inbound, HTTP/1.1 and HTTP/2 over TLS, CONNECT and plain requests. Settings are `{"server": {"domain", "certificateFile", "keyFile"}, "clients": []}`; a save checks that the certificate is for the domain, and the files are read again when they change.
- Logins: username is the client's email, password `DeviceLogin(account password, device)`. `/.well-known/browser-proxy` on the inbound's own name takes `POST` (claim a seat), `GET` (ask how it stands) and `DELETE` (leave), and answers a refusal with `login`, `expired`, `quota`, `disabled`, `userLimit` or `ended`. Without a login every path is a 404.
- Seats: a browser is one connection of the ledger (`internal/seats`), whose device is the login's. A pinged HTTP/2 connection keeps the seat; without one it is freed after 10 s of silence. `Hold.Moved` tells an engine that the same device sits somewhere else now, which is not an admin's disconnect.
- Traffic is counted per login on the browser's side and booked by `BrowserJob` every 10 s; what is left at a stop is handed over like the other engines'. The speed limit is a token bucket per account in the proxy, since `manifold_speed` tells users apart by tunnel address and a browser has none. It is a budget beside the one of the other engines.
- Routing: a rule that names the inbound's tag sends its connections through a loopback inbound of Xray, `~route~<tag>`; without a rule the proxy dials by itself.
- `BrowserAccessJob` (30 s) attaches the users who lack one to every enabled Browser inbound, while `appEnable` and `appBrowser` are on. The app profile carries `browser: [{locationId, name, host, port, username, password}]`; no subscription body, link or file does.
- Nodes: capability `browser`. An older node is refused such an inbound with a clear message.
- `deploy/test/browser-e2e.sh` runs a real panel, or the installed service, with curl in the browser's place in a namespace of its own.

## 5. Gap analysis

"3x-ui today" was checked against the source on 2026-11-14.

| Feature | 3x-ui today | Asked for by | Work |
|---|---|---|---|
| Xray protocols (VLESS, VMess, Trojan, Shadowsocks, Hysteria, TUIC, MTProto) | Present | 3x-ui | None |
| Standard kernel WireGuard (`wg-quick`) | Absent; its WireGuard inbound runs inside Xray in userspace | User, WGDashboard | Built in 0.3.0 (4.3) |
| AmneziaWG | Present | Not wanted | No longer offered for new inbounds (0.3.0) |
| OpenVPN | Absent | User, NX | Built in 0.2.0 (4.4) |
| L2TP/IPsec | Absent | User | Built in 0.4.0 (4.5) |
| A browser on the VPN by itself, through an extension | Absent | User | Built in 0.29.0 (4.30) |
| Multi-node over mTLS, node health | Present | NX | Extend to new engines |
| Roles, admins, resellers, ownership, ledger | Absent | NX | Built in 0.6.0 (4.6) |
| Plans | Absent | NX | Built in 0.6.0 |
| Audit log | Absent | NX | Built in 0.6.0 |
| Webhooks with outbox and replay | Absent (in-process bus only) | NX, Mirza sync | Built in 0.10.0 (4.7) |
| API tokens | Present, 4 scopes | NX | Add reseller scope |
| Two-factor login (TOTP) | Present | NX | Check recovery codes and session list |
| Single sign-on | LDAP only | NX | Add OIDC |
| Command palette, PWA | Present | NX | None |
| Backup and restore | Present (DB backup, Telegram delivery); full backup with certificates and a move check built in 0.5.0 (4.10) | NX | Scheduled, encrypted, with retention, to a directory, S3 or SSH: built in 0.10.0 (4.15) |
| First-run setup wizard | Not found | NX | Build |
| Panel self-update | Present | NX | Repoint at the fork's releases |
| Hosts and domain fronting | Present (`Host` model, hosts page) | NX | Compare in detail |
| Managed node-to-node tunnels with status view | Built in 0.5.0 (4.8, 4.9): kernel and BackPack tunnels, relays managed by API, state on the overview | NX, user | Groups of origins with failover and balance built in 0.12.0 (4.8); a test of every tunnel kind between two servers with a recommendation built in 0.22.0 (4.21); traffic limits per tunnel and a REALITY tunnel kind open |
| WARP, NordVPN, PIA outbound integration | Present | NX | None |
| Subscription page themes, usage CSV | Partial or unverified | NX | Themes and a theme catalogue built in 0.8.0 (4.12), usage history in 0.7.0 |
| Certificate store with ACME, wildcards, renewal | Absent | NX | Built in 0.11.0 (4.17) |
| Import from other panels, keeping old links | Absent | User | Built in 0.11.0 (4.18) |
| Prometheus metrics, Grafana | Absent | NX | Built in 0.10.0 (4.16) |
| Shop: customer portal, payments, agents, promotions | Absent | NX Shop addon | Mirza Bot covers this |
| Addon platform, licence system | Absent | NX | Addon groundwork built in 0.12.0 (4.19); no licence system |
| NaiveProxy, AnyTLS, ShadowTLS, Mieru, Snell, SSH, OpenConnect and similar | Absent (needs sing-box) | NX | Out of MVP |

## 6. Roadmap

| Phase | Scope | Done when |
|---|---|---|
| P0 Foundation | Private mirror; own README and guides; base project's pages, sponsor feature, links and self-updater removed; program, service, paths, interface and notification texts named Manifold; own installer, management command, systemd unit and release workflow; CI trimmed to one gate | Done 2026-11-14. Open items in 8.1 |
| P2 OpenVPN | Engine 4.4, inbound form, `.ovpn` in the client pages and the subscription page, traffic and limits, node support | Done 2026-11-14 (0.2.0). A real client connects, is billed, is held to its device limit and is cut off when disabled or out of quota, on this server. Open items in 8.2 |
| P1 WireGuard | Engine 4.3, inbound form, `.conf` and QR in the client pages, traffic and limits, node support, takeover of existing servers | Done 2026-11-14 (0.3.0). A real peer connects, is billed, loses its peer when disabled or out of quota, and an interface `wg-quick` already runs is taken over with its WGDashboard names and usage while its peer keeps connecting. Open items in 8.3 |
| P3 L2TP/IPsec | Engine 4.5, inbound form, the account's four values in the client pages, traffic and limits, node support, installer and unit | Done 2026-11-15 (0.4.0). A real L2TP client behind NAT connects through IPsec, is billed, is held to its device limit and is cut off when disabled or out of quota, under the installed service on Ubuntu 22.04, 24.04 and 26.04. No phone or Windows machine has connected yet. Open items in 8.4 |
| P6a Tunnels and moves | 4.8 to 4.10, and the OpenVPN profile options of 4.4 | Done 2026-11-16 (0.5.0). A real GRE link between two network namespaces carries a forwarded port from a third, masqueraded and with the user's address kept; a BackPack reverse tunnel runs the packaged binary at both ends and carries a forwarded port; a real OpenVPN client connects on RSA keys with tls-auth and an MTU; the installed service makes a full backup and restores it, on Ubuntu 22.04, 24.04 and 26.04. Open items in 8.5 |
| P4 Access model | Items in 4.6 | Done 2026-11-17 (0.6.0). A reseller creates users only within its limits and plans and reaches only its own, checked through the API by `internal/web/access_http_test.go`. Open items in 8.6 |
| P5 Events and API freeze | Items in 4.7; OpenAPI v1 for accounts, plans, resellers, usage | Events and webhooks done 2026-11-17 (0.10.0): a test receiver verifies the signature of each delivery, retries are scheduled and a delivery survives a restart in the outbox. The OpenAPI v1 freeze is still open. Open items in 8.10 |
| P6 NX-parity operations | Setup wizard, backup upgrades, OIDC, managed tunnels, subscription themes, usage CSV | Largely done 2026-11-17 (0.7.0 to 0.12.0): usage, speed limits, subscriptions and themes, nodes, shared ports, scheduled backups, metrics, certificates, importers, tunnel groups, addon groundwork. The setup wizard and OIDC are still open. Open items in 8.7 to 8.14 |
| P7 Mirza Bot | Section 7 | A purchase in the bot yields one account with every protocol output, and panel events update the bot without polling |

The protocol engines come first because they carry the most technical risk and everything else builds on the account model they must fit into. The phases keep their numbers; they are built in the order of the table.

## 7. Mirza Bot phase (outline)

Findings that shape it:

- The bot already has a driver layer: `panels/BasePanelDriver.php` with `create`, `read`, `revokeSub`, `remove`, `modify`, `changeStatus`, `resetUsage`, `extendService`, `extraVolume`, `extraTime`, and drivers for 3x-ui (`XuiSingle.php`) and WGDashboard among twelve.
- The Telegram Mini App ships only as a built bundle (`app/assets/*.js`); its source is not in the repository. A better customer UI means writing a new Mini App against `api/miniapp.php`.
- The bot core is two large files: `admin.php` (about 9,500 lines) and `index.php` (about 6,900 lines).

Work:

1. New driver and API client for Manifold, against the OpenAPI v1 frozen in P5.
2. Webhook receiver replacing polling cron jobs where the panel now pushes events.
3. Multi-protocol delivery: subscription link, WireGuard `.conf`, `.ovpn`, L2TP credentials, per product.
4. Reseller mapping between the bot's agent system and panel resellers.
5. New Mini App and bot message redesign.

## 8. Repository and fork maintenance

Branches in `FarzadSec/Manifold`:

- `main` — the product branch.
- `upstream-main` — pristine `MHSanaei/3x-ui` `main`. It only ever fast-forwards from upstream and is then merged into `main`.
- Phase branches (`p0/foundation`, `p1/wireguard`, …) — where work happens before it reaches `main`.

Manifold's documents live in `manifold/`, a directory upstream does not have: this file, and `docs/` with the installation, usage and development guides. The merge procedure and the list of removed paths are in `docs/development.md`.

What must stay from the base project: the `LICENSE` file and the attribution in `NOTICE`. Both are conditions of the GPL-3.0 licence the code is used under. The Go module path (`github.com/mhsanaei/3x-ui/v3`) also stays: it is an internal identifier no user sees, and changing it would rewrite the imports of every Go file and turn every upstream merge into a conflict.

3x-ui moves fast (4,011 commits; last upstream commit 2026-11-13). To keep merges cheap:

- New work lives in new packages: `internal/wgquick`, `internal/openvpn`, `internal/l2tp`, `internal/egress`, and later `internal/rbac` and `internal/webhook`.
- Upstream features the product does not use (AmneziaWG, Xray's WireGuard inbound) are switched off and hidden, not deleted.
- Edits to shared upstream files stay as small as the integration allows.
- Upstream is merged on a fixed cadence, not ad hoc.

GitHub Actions: three workflows. `ci.yml` is the gate: phase branches run the fast jobs (about 20 runner minutes), `main` and pull requests run everything (about 52). `vendor.yml` republishes `go mod vendor` to the `build/vendor` branch whenever dependencies change. `release.yml` builds the Linux packages, installs and exercises them on three Ubuntu versions, and publishes them when `product_version` on `main` names a version with no release yet, or when a version tag is pushed. The base project's release, Docker, CodeQL, mutation-test and cache-cleanup workflows are removed.

Build verification: the workspace this plan is written from cannot reach the Go module proxy, so it builds and tests offline from `build/vendor`, and CI in this repository is the final word on every change.

### 8.1 Open items after P0

- Fixed in 0.2.0: the installer reported success for a panel that died right after starting. It now waits until the service's own process holds the panel port.
- The Nodes page still shows its update actions. Nodes refuse them with a clear message; the buttons, the bulk selection that only served them and their tests are to be removed.
- Done in 0.3.0: AmneziaWG is no longer offered for a new inbound, and `wireguard` is the kernel engine.
- The Nodes page shows each node's base version, not its product version.
- The release workflow's arm64 package is built but only the amd64 package is installed and exercised on a runner.
- The container image is not built or started in CI. The Dockerfile, entrypoint and compose file were changed together with the installer and are checked only by the shell linter.
- `inbound-form-modal.test.tsx` ("keeps the persisted node share strategy through the nodes-loading race") timed out once on a runner and passed on the runs before and after; it is a timing-sensitive test inherited from the base code.

### 8.2 Open items after OpenVPN

- Fixed in 0.4.0: under the installed service no OpenVPN inbound started on systemd 245 to 251 (Ubuntu 22.04, Debian 11), because `ProtectClock` closed `/dev/net/tun`. The engine had only been run with clients outside the unit.
- OpenVPN on a remote node is covered by a unit test of the capability check only. No test runs a master, a node and an OpenVPN client together.
- Shared quota across protocols rests on the one traffic row per account that every engine writes to. It is not exercised by a test that uses an OpenVPN client and an Xray client on the same account.
- The online mark of an OpenVPN account is recorded through the Xray process's online set, as the other side engines do, so it is missing while Xray is down. Traffic and limits do not depend on it.
- "Copy all links" on the Inbounds page includes the `openvpn://` links, which are of no use outside the panel.
- After the panel is killed (not stopped), the NAT table of an OpenVPN inbound stays until the next start cleans it up. `manifold uninstall` right after such a kill leaves it behind.
- The container image now carries OpenVPN but, like the rest of the image, is not built or run in CI.

### 8.3 Open items after WireGuard

- The engine's tests on the development machine ran against `wireguard-go`, which `wg-quick` falls back to on a kernel without the module. The kernel module itself is exercised only on the CI runners: `vpn-e2e` on Ubuntu 26.04 with its AppArmor profile for `wg-quick`, and since 0.4.0 the release smoke test under the systemd unit on Ubuntu 22.04, 24.04 and 26.04. No other distribution is tested.
- Fixed in 0.4.0: `manifold uninstall` left the inbounds' configs, private keys included, in `/etc/wireguard`.
- Under that AppArmor profile a hook can run `ip`, `wg`, `nft`, `iptables` and little else. An imported server whose hooks need more keeps failing to start until the admin extends the profile; the import does not check for this.
- WireGuard on a remote node is covered by a unit test of the capability check only, like OpenVPN.
- An inbound made before 0.3.0 switches from Xray to the kernel interface on update. No test updates a real 0.2.0 server with such an inbound; a client that was given the first address of the subnet would collide with the server's.
- NAT covers IPv4 only. IPv6 addresses of an imported server are carried over; forwarding and NAT for them is left to the server's own hooks.
- The import reads WGDashboard's SQLite database only, and only on the panel's own server. Peers of an interface that lives on a node cannot be imported.
- The branches of `internal/web/service/xray.go` that built Xray's WireGuard peer list are no longer reached. They stay to keep upstream merges cheap.
- Saving a WireGuard inbound on a server without `wireguard-tools` succeeds; the form warns and the inbound starts once the package is there. OpenVPN refuses the save instead. One of the two behaviours should become the rule.
- The container image carries the WireGuard tools but, like the rest of the image, is not built or run in CI.

### 8.4 Open items after L2TP/IPsec

- One browser test opens the panel's pages against the installed service (`deploy/test/panel-ui.cjs`, in the release smoke test): it creates the three engines' inbounds and a client through the forms and requires the client's two windows and the subscription page to show something to hand out for each. Nothing else of the interface is driven this way: editing, limits, nodes and the Xray protocols' forms are covered by component tests only.
- The first tab of the subscription page offers the subscription address and its QR code to every account, also to one that has only OpenVPN or L2TP, where a proxy app would import nothing from it.
- The only client that has connected is the test's own: strongSwan, xl2tpd and pppd on Linux, behind a NAT router. No Windows, macOS, iOS or Android device has. The IKE and ESP offers for them come from their documentation, and Android versions 6 and 7 are known to mishandle the SHA-256 ESP offer that the server prefers.
- No session has run for longer than about a minute. Rekeying is left to the client since 0.28.0 (`rekey_time = 0s`); that phones stay connected past an hour is still to be seen.
- Two devices behind one public address: `unique = never` keeps strongSwan from throwing one out for the other since 0.28.0. Two that also use the same inner port still need strongSwan's `connmark` plugin, which is not used.
- A server behind NAT (a cloud address mapped onto a private one) is not tested. Windows needs a registry change for such a server, and whether strongSwan's default identity is accepted there by every client is unknown.
- Fixed in 0.28.0: a peer that vanished kept its IPsec state, because the connection set no dead peer detection.
- The module that lets the kernel carry L2TP sessions (`l2tp_ppp`) is in `linux-modules-extra` for the kernels Ubuntu 22.04 and 24.04 started with. Without it xl2tpd relays every packet itself, which works and is slower; the installer does not install that package. Both ways are exercised by the release smoke test: the 22.04 runner (kernel 6.8) has no module, the 24.04 and 26.04 runners (kernel 7.0) do.
- The installer's package names for strongSwan outside Debian and Ubuntu, and the service name it starts there, are taken from those distributions' documentation and have not been run.
- L2TP on a remote node is covered by a unit test of the capability check only, like the other two engines.
- Fixed: an account that is disabled is cut off at once.
- The L2TP and OpenVPN engines share the pace of restarts and the reasons of failures since 0.28.0 (4.29); their validators for subnets, DNS lists and user names are still two.
- L2TP is not available in the container image.

### 8.5 Open items after tunnels and full backups

- Fixed in 0.14.0: BackPack tunnels did not start under the installed service from 0.5.0 on. The service's bin folder is relative to its working directory and BackPack runs in its config's folder, so both paths it was given pointed inside `bin/tunnels`; the tests used absolute temporary paths. The relay smoke test now starts a BackPack end under the unit.
- No tunnel has run between two real servers: the GRE test uses network namespaces on one runner, and the BackPack test runs both ends on one host over loopback. Real paths (GRE through a provider's filter, BackPack transports through DPI) have to be seen.
- The tunnel test's end-to-end runs build every tunnel of its catalogue between two namespaces and carry TCP and UDP through it, the BackPack ones also under the installed service.
- A BackPack process dies with the panel, so a panel restart or update interrupts BackPack tunnels for a few seconds while kernel links stay up.
- Keeping each user's address is built for kernel links only; BackPack reverse tunnels offer the PROXY protocol instead, which the inbounds behind them must accept.
- BackPack's `pck` and `sni` carriers need `AF_PACKET`, which the unit allows; since 0.28.0 the end-to-end runs start them.
- A relay that is itself behind NAT with a mapped address must have its public address entered in the tunnel; the panel detects only its own public address.
- 0.26: BackPack's `[direct]` engine (relay dialling a reverse tunnel, and the return tunnel when the client end dials) ran end to end over loopback only (`tcpmux`/`ws`, both directions of ports); `stealth` and `wss` there are covered by their configuration only. The kernel end-to-end test cannot run in a sandbox without GRE/SIT modules, so the IPv6 forwarding change is covered by unit tests and the conntrack change by a namespace test (`XUI_EGRESS_E2E`). `pck`, `xdi` and `sni` bind raw IPv4 sockets in BackPack and take no IPv6 peer. BackPack's `mss` for a reverse or direct tunnel over a path that drops ICMP is not written; a tunnel that connects and then stalls on transfers needs it set by hand. Tunnel groups still take their ports as rows.
- Per-protocol health: the reverse end-to-end test (`XUI_BACKPACK_BIN`) checks TCP and UDP through the health forward; it ran with BackPack v1.8.5 for both dialers in 0.26; only unit tests and `nft -c` of the mixed group map ran. Against a far end on an older panel, TCP and UDP read as not answering (noted in `error`); a reverse relay end then shows degraded. A host firewall other than iptables/ufw (firewalld's own nft table) may still drop the far end's probes to 61990. A tunnel that already forwarded port 61990 keeps it and its BackPack fails to bind one of the two. Reverse group members need tunnel ids below 16384 and the `dummy` kernel module.
- The full backup holds certificate files of at most 1 MiB found under certificate and key fields; a path written elsewhere (an Xray template outside those keys, a script) is not carried.
- A failed import now puts back the files the restore wrote. A database that went in is kept even when what follows fails (starting Xray, resending tunnels); the error is reported and the panel restarts on it.
- Scripts a WireGuard inbound's `PreUp`/`PostUp`/`PreDown`/`PostDown` lines run are not carried; only the lines are, in the database.
- A full backup over 50 MB never reaches Telegram, nor one over a Discord channel's upload cap; only the panel's download and the backup targets carry it.
- Since 0.14.0 Manifold Relay's package leaves Xray, mtg and the geo files out; the program itself still holds their code (see 8.16).

### 8.7 Open items after limits and usage (0.7.0)

- Xray's connections are not listed one by one: the client window shows how many addresses are in use, and the IP log which. OpenVPN, L2TP and WireGuard sessions are listed, with a button to end each.
- The speed limit does not reach MTProto (its own sidecar) or traffic a routing script decides.
- Usage history rows are kept per email; a user deleted and recreated under the same name within a day of the daily prune inherits the old rows.

### 8.9 Open items after nodes (0.9.0)

- SSH install downloads the installer from GitHub on the server; a server that cannot reach GitHub needs the package copied by hand (`install.sh --package`).
- Node templates (one configuration applied to many nodes) are not built; a node's inbounds are created on it from the master as before.
- Live connections per node are still not listed (see 8.7).

### 8.28 Open items after browser inbounds (0.29.0)

- Checked with Chrome on Linux against a real panel, and with curl against the installed service. No customer's browser has used it on a filtered line yet; what a filter makes of an HTTPS proxy on a foreign address is not known, and a relay with a tunnel in front of it is the answer the panel has.
- UDP is not carried. CONNECT-UDP would let QUIC and calls through, but Chrome uses it for no proxy an extension sets.
- The browser's own requests (updates, translation lists) go around an extension's proxy in Chrome. Nothing an extension can do changes that.
- A speed limit is one budget for a user's browsers and another for the rest of the user's connections on the same server.

### 8.27 Open items after BackPack 2.1 (0.28.0)

- No tunnel of 2.1 has run between two real servers or through a filter: all runs were between network namespaces. `spoof` ran where nothing drops forged packets; REALITY's cover site was a server of the test's own.
- arm64 of the three helper programs was not run; their checksums are those published.
- `fou-gre`, `gue-ipip` and `xgre` and AmneziaWG are run by BackPack's process and end with the panel, unlike the panel's own kernel links.
- Stalled phones stop a whole `quic` tunnel, on 1.8.5 as on 2.1 (ten were enough), and a direct `pck` one. Neither buffer can be set in BackPack's file.
- Moving a tunnel is one way: there is no button back to 1.8.5. A tunnel made new, or an older pairing code imported again, is the way back.
- A BackPack 1.8 or older that the panel does not run (an admin's own install) and that captures packets still keeps `pck` and `sni` of 2.1 down on that server.

### 8.26 Open items after the live speed and the engines (0.28.0)

- L2TP, MTProto and AmneziaWG speeds are covered by unit tests on their counters; no real session was measured in the lab.
- For an Xray user the core counts all inbounds together, so an account's speed is not split by Xray inbound; the live page says so when it is filtered by an Xray protocol.
- Tunnel protocols count what billing counts, headers included: a user sees 5 to 9 % more than a speed test inside the tunnel shows.
- One OpenVPN inbound over UDP uses one CPU core. The answer is a second inbound, or data-channel offload once its counters are shown to be exact.
- A client on an inbound that speaks UDP (Hysteria, mKCP, Shadowsocks with UDP, XHTTP over HTTP/3) can only be cut by restarting Xray.
- Others behind a cut client's address (one NAT, or a tunnel that ends on this host) lose their connections to the same port with it, and connect again.

### 8.25 Open items after the relay overview

- Tunnel history is memory only and starts empty after a restart; the hour chart fills over the next hour.
- `pages/index`'s relay branches (`TunnelsCard`'s full table, `BusinessStrip`'s and `OverviewActionBar`'s edition checks) are no longer reached on a relay and can go once the full overview's redesign lands.

### 8.24 Open items after the panel look (2026-12)

- Values are kept left to right inside right-to-left pages where the overview, the inbound, client and tunnel lists and every input show them; other pages' dialogs (stats, history, info) are not all wrapped yet.
- Pages keep some colours of their own (traffic bars, inbound tags, the subscription page); they follow the theme's tokens only where they already read them.

### 8.23 Open items after the user limit (0.23.0)

- No end-to-end run holds a single-user account across OpenVPN, L2TP and WireGuard on a master and a node with real clients. Each engine's own tests, the seat sync job's test and the node contract cell cover the parts; `make node-e2e` does not start the VPN engines.
- How long the built-in L2TP clients of Windows, macOS, iOS and Android wait for a login was not tested; the wait is 20 s.
- No webhook says that a connection was refused.
- Users created in parallel can pass a reseller's cap on the number of users.
- Two devices that use one WireGuard key at one location are not told apart and take the tunnel from each other; a plan for two people who both use WireGuard at one location needs two accounts.
- A node on an older version has no `POST /seats/sync`: it counts its own seats alone and the master's plan never reaches it. A relay needs 0.23.0 to forward ESP.
- DT Connect's quick close was not tried on a Windows client with OpenVPN 2.5 and without DCO.

### 8.22 Open items after the tunnel test (0.28.0)

- No test has crossed a real filtered path. The conditions are made by `deploy/test/pathimpair` between two namespaces on one host.
- The user-space path carries about 200 Mbps; differences between tunnels above that were only seen between namespaces without it.
- UDP is measured up to what a step's share of the data allows in 250 ms (about 134 Mbps in the quick test's full rounds); a faster path reads as that, for every tunnel alike.
- BackPack listens for `pck` and `sni` on the address of the default route. Between servers that reach each other over another interface these kinds fail in the test, with "no answer".
- A break shorter than about 1.5 seconds after a restart is not seen, and shown as no time.
- The test uses one detected address of a server unless the admin enters another.
- The leave of a link's maker is lost when its panel restarts; the pairing code remains.
- The address a leave is aimed at is the one the other server gives for itself; it is not compared with where its calls come from, which is a proxy's address for many.
- A layer-3 or kernel tunnel gives the relay an interface to the panel's server: what listens there on every address is reachable from the relay, whatever is forwarded. A rule that lets in only the forwarded ports is not built.
- Tunnels that need a helper program (`native`, `xhttp`, `vision`) were tested for the messages of a missing helper only; no test measured or created one.
- Once in CI a managed relay did not answer within 15 s while a tunnel was being created; the cause is not known.

### 8.21 Changes in 0.21.0

- The subscription path serves `<link>/openvpn` and `<link>/wireguard`: one block per app location in the locations' order (inbounds in no location last), the OpenVPN login once, a QR code per WireGuard config and a ZIP of all of them. Files are named after the location and fetched as `/openvpn/<n>`, `/wireguard/<n>` and `/wireguard/all.zip`; the pages answer exactly when the subscription does (subscriptionBody off, as on the info page). For customers without the app, iOS ones included.
- `GET /panel/api/clients/subEntries/:subId` is `subLinks` with each link's inbound and app location, so a sales bot sends one location's file and links the pages for the rest.
- Open: the pages are not themed by the subscription page theme; they carry their own small style.

### 8.20 Changes in 0.20.0

- The installer asks for the database on a first install (`--db`, `--db-dsn`); `manifold` → 27 and `manifold db` show it and move the panel between SQLite and PostgreSQL. `migrate-db --to-sqlite` copies a PostgreSQL panel into SQLite. The status lines name the database, and `doctor` checks that its PostgreSQL server answers.
- A PostgreSQL backup restores through psql in one transaction and merges duplicate device rows; the restore now needs `psql` beside `pg_restore`. The panel runs the newest installed version of `pg_dump`, `pg_restore` and `psql` itself: Debian's wrapper chose the newest `pg_dump` but the local cluster's `pg_restore`, which could not read the panel's own backups, on Ubuntu 22.04 and 24.04 with their distribution's server beside PostgreSQL 18. The script leaves out settings an older server lacks, as `pg_restore` does when it talks to the server itself. Messages that named 3x-ui's `x-ui` command name Manifold's.
- Open: a local PostgreSQL server is set up on Debian, Ubuntu and the RHEL family from the PostgreSQL project's repository and checked in the release job on Ubuntu only; openSUSE and Arch get their distribution's server untested.

### 8.19 Changes in 0.17.0

- The PasarGuard comparison was carried out in Manifold's own model: role scopes, bounds, plans and inbounds, per-account overrides, account switch-off and role policies, token request caps, a node proxy and linked inbounds across nodes. Manifold keeps its full-panel nodes; PasarGuard's per-resource permission catalogue was not copied, since tiers and roles already cover it.
- Open: an edit carried to a linked copy that the copy's node refuses (a port taken there, say) is reported and leaves that copy as it was; unlink it to edit it alone. Linked copies share one remark, so a subscription shows the same name for each; locations tell them apart in the app.

### 8.18 Changes in 0.16.0

- OpenVPN and L2TP read a client's `userLimit`; `limitIp` is left to Xray and kernel AmneziaWG. The `ClientUserLimitSplit` upgrade copied the old cap of every tunnel account, in its record and every inbound's copy, and of each plan reaching a tunnel inbound.
- The subscription page shows, under each service, the account and how many may use it at once, with the password for OpenVPN and L2TP; `?format=info` leaves these out.
- Links without a subscription or panel domain use the public IPv4 the panel looks up at start and every 10 minutes, then the hostname.
- The admin and node models of PasarGuard were compared with Manifold's; the proposal is in the project notes and waits on a decision.

### 8.17 Open items after the app API (0.15.0)

- Sessions do not expire on their own; they end on logout, device removal, a new link or name, or app access being switched off.
- AmneziaWG, TUIC, MTProto and MASQUE entries reach the app as links without an outbound; the app runs what Xray, OpenVPN and the system's L2TP client can.
- Minimum and latest app versions are not announced by the panel; the app reads its own releases.

### 8.16 Open items after Manifold Relay (0.14.0)

- A relay's version is learnt only when the managing panel talks to it (saving a tunnel, a resync, opening the Relays window); nothing polls relays in the background.
- The relay package still holds the whole panel program; only Xray, mtg and the geo files are left out. A build without the Xray library and the inbound code would be smaller still.
- The login page of a relay still says Manifold, so as not to tell an outsider the server is a relay.

### 8.15 Open items after the installer and menu (0.13.0)

- IP certificates are HTTP-01 only: the TLS-ALPN-01 solver does not answer for an IP address (RFC 8738's reverse-DNS SNI).
- The firewall menu manages ufw, so Debian and Ubuntu; elsewhere the admin uses the distribution's own firewall.
- The installer's certificate step needs port 80 free while it runs; it does not offer DNS-01, which the menu and `manifold cert issue -dns` do.

### 8.14 Open items after the addon groundwork (0.12.0)

- The panel does not run addons (no sidecar process or container management) or list a catalogue of them; the admin runs the addon and pastes its manifest.
- An addon's UI is a link, not embedded in the panel.

### 8.13 Open items after tunnel groups (0.12.0)

- An Xray-based tunnel kind (VLESS + REALITY between relay and origin, so the link looks like TLS to a real site) is not built; groups balance kernel, layer-3 and BackPack reverse tunnels.
- Since 0.24.0 the panel that manages a relay builds groups for it too; it cannot yet show the relay's own view of a placed group (which members it chose), only its own ends' states.
- Measured weights know no capacity beforehand: a slow link is found by its queue, so it fills for a minute or two before its share has shrunk.
- One update moves sticky clients once: the old division was random and cannot be reproduced.
- ESP in a group is covered by unit tests and `nft -c`; no IPsec client crossed one in a test.
- The log of switches and the counters are memory: the log starts empty after a restart, the counters with a table made anew.
- Several clients behind one relay cannot use raw ESP to the same origin at once unless users' addresses are kept, since ESP has no port to tell them apart; NAT traversal is not affected.

### 8.12 Open items after the importers (0.11.0)

- Marzban admins, PasarGuard groups and Hiddify owners are not mapped to resellers; an import can give all its users to one owner.
- Remnawave's squads and Marzban's per-user inbound exclusions are not carried; a user lands on every inbound picked for its protocols.
- Users on hold or with a first-use start are imported with their time starting now (each is listed in the preview's warnings).

### 8.11 Open items after the certificate store (0.11.0)

- DNS providers are Cloudflare and ArvanCloud, checked against their documented APIs with recorded calls, not a live account.
- HTTP-01 and TLS-ALPN-01 bind the port themselves; they do not yet share it with the panel's shared-port router (4.14) or a web server already on 80.
- Deleting a certificate leaves the copies on nodes in place.

### 8.10 Open items after webhooks (0.10.0)

- Soroush, Rubika and SMS channels are not built; Bale and ntfy are. A per-admin Telegram channel still goes through the base code's bot.
- Changes a node makes on its own (its own cron) reach the master's webhooks only through the user watcher, not as `user.updated`.

### 8.8 Open items after subscriptions (0.8.0)

- A theme is one for the whole panel; NX's brandings (a theme per reseller or per host) are not built.
- The theme catalogue lists one theme beyond the two built in; more are added to `sub-themes/` in this repository.
- sing-box profiles are checked against the format in tests, not yet by running a sing-box binary in CI.

### 8.6 Open items after the access model

- The token rate limit counts in the panel's memory, so it starts again when the panel restarts.
- Translations of the new pages exist in English, Persian, Russian and Simplified Chinese; the other ten locales show English.
- A reseller's users stay on the nodes they were on; nodes are not yet limited per reseller beyond the allowed inbounds.

## 9. Assumptions and open decisions

Assumptions made where no answer was given:

- **NX Panel**: features are re-implemented from its public docs; nothing of its code or UI is reused.
- **WGDashboard**: its Python codebase is not forked; its WireGuard mechanism is reproduced in Go (4.3), and an existing server is taken over through the import in the Inbounds page.
- **Phase one** is the panel only, starting with the protocol engines.

Open decisions:

1. **"Same UI"**: assumed to mean 3x-ui's React and Ant Design interface, extended consistently for the new protocols and pages. NX's interface cannot be copied.
2. **sing-box-only protocols** from NX (constraint 3): excluded from the MVP unless required.
3. **IKEv2**: whether it should be offered next to L2TP from the same strongSwan. Android from version 12 on has no L2TP in its own VPN settings and does have IKEv2, so today such a phone can only be served by another protocol's app.
