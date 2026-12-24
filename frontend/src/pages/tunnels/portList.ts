import type { PortForward } from '@/generated/types';

import { carriesUDPAlone, mapsPorts, onV1, protocolId, protocolOf } from './protocols';
import { isKernel } from './tunnelInfo';

// The form's twin of internal/tunnel/ports.go: both are held to
// internal/tunnel/testdata/port-lists.json, so a list the form accepts is one a save takes.

export interface PortListError {
  key: string;
  params: Record<string, string>;
}

export type PortListResult = { forwards: PortForward[] } | { error: PortListError };

// BackPack refuses a configuration past these (internal/tunnel/portmap in v1.8.5).
const BACKPACK_RANGE_MAX = 1024;
const BACKPACK_PORTS_MAX = 4096;

// A kernel link's rules name each port of a range that goes to other ports.
const SHIFTED_RANGE_MAX = 4096;

const isBackPack = (kind: string) => kind === 'reverse' || kind === 'l3';

// PortListMore is what else of a tunnel's settings its port list depends on.
export interface PortListMore {
  engine?: number;
  carrier?: string;
  // peerIp is the far end's tunnel address, whose family a machine behind it must share.
  peerIp?: string;
}

const shapeOf = (kind: string, transport: string, more: PortListMore) => ({
  kind,
  settings: { engine: more.engine, transport, carrier: more.carrier },
});

// hasInterface tells a tunnel with an address on the far side from one whose ports BackPack itself
// carries to the far end's loopback; a list for no kind in particular has none.
const hasInterface = (kind: string, more: PortListMore): boolean =>
  (isKernel(kind) || isBackPack(kind)) && !mapsPorts(shapeOf(kind, '', more));

const isIPv4 = (text: string) =>
  /^(\d{1,3}\.){3}\d{1,3}$/.test(text) &&
  text.split('.').every((p) => Number(p) < 256 && String(Number(p)) === p);

// canonicalIP writes an address as Go does, or null when it is none.
function canonicalIP(text: string): string | null {
  if (isIPv4(text)) return text;
  if (!text.includes(':') || !/^[0-9a-fA-F:.]+$/.test(text)) return null;
  try {
    return new URL(`http://[${text}]/`).hostname.slice(1, -1);
  } catch {
    return null;
  }
}

const isLoopback = (ip: string) => ip.startsWith('127.') || ip === '::1';

// Link-local holds the clouds' metadata services, which no port should publish.
const isUnreachable = (ip: string) =>
  isIPv4(ip)
    ? ip === '0.0.0.0' || ip.startsWith('169.254.') || /^2(2[4-9]|3\d)\./.test(ip)
    : ip === '::' || /^(fe[89ab]|ff)/.test(ip);

function normalizeHost(kind: string, more: PortListMore, raw: string): string {
  const text = raw.trim().replace(/^\[|\]$/g, '');
  if (text === '') return '';
  const host = canonicalIP(text);
  if (host === null) throw new ListError('hostNotIP', { host: text });
  const inside = hasInterface(kind, more);
  if (isLoopback(host) && !inside) return '';
  if (isLoopback(host) || isUnreachable(host)) throw new ListError('hostUnreachable', { host });
  const peer = more.peerIp ? canonicalIP(more.peerIp.trim()) : null;
  if (inside && peer && isIPv4(peer) !== isIPv4(host)) throw new ListError('hostFamily', { host });
  return host;
}

interface PortRange {
  low: number;
  high: number;
}

const rangeText = (r: PortRange) => (r.low === r.high ? `${r.low}` : `${r.low}-${r.high}`);

// atoi accepts what Go's strconv.Atoi does.
function atoi(text: string): number | null {
  return /^[+-]?[0-9]+$/.test(text) ? Number(text) : null;
}

class ListError extends Error {
  constructor(
    readonly key: string,
    readonly params: Record<string, string> = {},
  ) {
    super(key);
  }
}

function parsePorts(raw: string): PortRange {
  const text = raw.trim();
  const dash = text.indexOf('-');
  const low = atoi((dash < 0 ? text : text.slice(0, dash)).trim());
  if (low === null || low < 1 || low > 65535) throw new ListError('notPort', { text: raw });
  if (dash < 0) return { low, high: low };
  const high = atoi(text.slice(dash + 1).trim());
  if (high === null || high <= low || high > 65535) throw new ListError('notPort', { text: raw });
  return { low, high };
}

const protosMeet = (a: string, b: string) => a === b || a === 'both' || b === 'both';

// checkCrossings refuses a port of the far end that another forward crosses on, on its way to a
// machine behind it: the far end could not tell the two apart.
function checkCrossings(kind: string, more: PortListMore, rows: PortForward[]) {
  if (!hasInterface(kind, more)) return;
  const on = rows.filter((f) => !f.off && f.proto !== 'esp');
  for (const f of on.filter((x) => x.host)) {
    const through = parsePorts(f.listen);
    for (const o of on.filter((x) => !x.host && protosMeet(f.proto ?? '', x.proto ?? ''))) {
      const at = parsePorts(o.target || o.listen);
      if (at.low <= through.high && through.low <= at.high) {
        throw new ListError('crossing', {
          port: o.listen,
          target: rangeText(at),
          through: f.listen,
          host: f.host ?? '',
        });
      }
    }
  }
}

// The reverse tunnel's udp transport exposes its ports over UDP alone, and reads both as UDP.
function normalizeForwards(
  kind: string,
  transport: string,
  more: PortListMore,
  rows: PortForward[],
): PortForward[] {
  const udpTransport = kind === 'reverse' && transport === 'udp';
  const out: PortForward[] = [];
  const seen: { r: PortRange; proto: string }[] = [];
  let esp = false;
  let total = 0;
  for (const f of rows) {
    const off = f.off ? { off: true } : {};
    if ((f.proto ?? '').trim().toLowerCase() === 'esp') {
      if (isBackPack(kind)) throw new ListError('espKernel');
      if (esp && !f.off) throw new ListError('espTwice');
      esp = esp || !f.off;
      out.push({ listen: '', proto: 'esp', ...off });
      continue;
    }
    const listen = parsePorts(f.listen);
    const target = (f.target ?? '').trim() !== '' ? parsePorts(f.target ?? '') : listen;
    if (target.high - target.low !== listen.high - listen.low) {
      throw new ListError('rangeSizes', {
        listen: rangeText(listen),
        target: rangeText(target),
      });
    }
    const host = normalizeHost(kind, more, f.host ?? '');
    const count = listen.high - listen.low + 1;
    const remapped = target.low !== listen.low || target.high !== listen.high;
    const byRules =
      isKernel(kind) || (host !== '' && !(isBackPack(kind) && !hasInterface(kind, more)));
    if (byRules && remapped && count > SHIFTED_RANGE_MAX) {
      throw new ListError('shiftTooLong', { count: `${count}`, range: rangeText(listen) });
    }
    let proto = (f.proto ?? '').trim().toLowerCase() || 'tcp';
    if (!['tcp', 'udp', 'both'].includes(proto)) {
      throw new ListError('badProto', { proto: f.proto ?? '' });
    }
    if (udpTransport && proto === 'tcp') {
      throw new ListError('udpTransport', { port: rangeText(listen) });
    } else if (udpTransport) {
      proto = 'udp';
    } else if (
      isBackPack(kind) &&
      proto === 'udp' &&
      !carriesUDPAlone(shapeOf(kind, transport, more))
    ) {
      throw new ListError('udpAlone');
    }
    if (isBackPack(kind) && count > BACKPACK_RANGE_MAX) {
      throw new ListError('rangeTooLong', {
        count: `${count}`,
        range: rangeText(listen),
      });
    }
    if (!f.off) {
      total += count;
      if (isBackPack(kind) && total > BACKPACK_PORTS_MAX) {
        throw new ListError('tooMany', { count: `${total}` });
      }
      for (const s of seen) {
        const overlaps = s.r.low <= listen.high && listen.low <= s.r.high;
        if (overlaps && protosMeet(s.proto, proto)) {
          throw new ListError('twice', { port: rangeText(listen) });
        }
      }
      seen.push({ r: listen, proto });
    }
    const fw: PortForward = { listen: rangeText(listen), proto, ...off };
    if (remapped) fw.target = rangeText(target);
    if (host !== '') fw.host = host;
    out.push(fw);
  }
  checkCrossings(kind, more, out);
  return out;
}

// splitTarget reads what follows the listen port: a port, a machine, or a machine and its port.
function splitTarget(text: string): { host: string; target: string; hasPort: boolean } {
  if (text.startsWith('[')) {
    const end = text.indexOf(']');
    const host = end < 0 ? text.slice(1) : text.slice(1, end);
    const rest = end < 0 ? '' : text.slice(end + 1);
    return rest.startsWith(':')
      ? { host, target: rest.slice(1), hasPort: true }
      : { host, target: rest, hasPort: false };
  }
  if (!text.includes('.')) return { host: '', target: text, hasPort: true };
  const colon = text.indexOf(':');
  return colon < 0
    ? { host: text, target: '', hasPort: false }
    : { host: text.slice(0, colon), target: text.slice(colon + 1), hasPort: true };
}

// parsePortList reads items such as 443, 2053-2096/both, 51820/udp, 443:2096, 443:192.168.10.5:80
// or esp, apart by commas, spaces or lines, for a tunnel of kind ('' checks no kind's limits). A
// leading ! keeps an item on the list, switched off.
export function parsePortList(
  text: string,
  kind: string,
  transport = '',
  more: PortListMore = {},
): PortListResult {
  try {
    const rows: PortForward[] = [];
    for (const item of text.split(/[,;\s]+/)) {
      if (item === '') continue;
      const off = item.startsWith('!');
      const body = off ? item.slice(1) : item;
      const slash = body.indexOf('/');
      const ports = slash < 0 ? body : body.slice(0, slash);
      const proto = slash < 0 ? '' : body.slice(slash + 1).toLowerCase();
      if (ports.toLowerCase() === 'esp' && slash < 0) {
        rows.push({ listen: '', proto: 'esp', off });
        continue;
      }
      if (proto === 'esp') throw new ListError('espPort', { text: item });
      if (slash >= 0 && !['tcp', 'udp', 'both'].includes(proto)) {
        throw new ListError('badProto', { proto });
      }
      const mapping = ports.replace('=', ':');
      const colon = mapping.indexOf(':');
      const listen = colon < 0 ? mapping : mapping.slice(0, colon);
      parsePorts(listen);
      const to =
        colon < 0
          ? { host: '', target: '', hasPort: false }
          : splitTarget(mapping.slice(colon + 1));
      if (to.hasPort) parsePorts(to.target);
      rows.push({ listen, target: to.target, proto, host: to.host, off });
    }
    return { forwards: normalizeForwards(kind, transport, more, rows) };
  } catch (err) {
    if (err instanceof ListError) return { error: { key: err.key, params: err.params } };
    throw err;
  }
}

// formatPortList writes forwards back as parsePortList reads them; notes are not part of a list.
export function formatPortList(forwards: PortForward[]): string {
  return forwards
    .map((f) => {
      let item = f.proto === 'esp' ? 'esp' : f.listen;
      if (f.proto !== 'esp') {
        if (f.host) item += `:${f.host.includes(':') ? `[${f.host}]` : f.host}`;
        if (f.target && f.target !== f.listen) item += `:${f.target}`;
        if (f.proto && f.proto !== 'tcp') item += `/${f.proto}`;
      }
      return f.off ? `!${item}` : item;
    })
    .join(', ');
}

// noteKey names a forward for its note, which the list itself does not carry.
export const noteKey = (f: PortForward) => `${f.listen}/${f.proto || 'tcp'}`;

// notesOf takes the notes of stored forwards, by the forward they belong to.
export function notesOf(forwards: PortForward[]): Record<string, string> {
  const notes: Record<string, string> = {};
  for (const f of forwards) if (f.note) notes[noteKey(f)] = f.note;
  return notes;
}

// withNotes puts the notes back on the forwards a list reads as.
export function withNotes(forwards: PortForward[], notes: Record<string, string>): PortForward[] {
  return forwards.map((f) => {
    const note = notes[noteKey(f)]?.trim();
    return note ? { ...f, note } : f;
  });
}

// forwardText is one forward as a person reads it: 443 → 192.168.10.5:80 TCP.
export function forwardText(f: PortForward): string {
  if (f.proto === 'esp') return 'ESP';
  const proto = { tcp: 'TCP', udp: 'UDP', both: 'TCP+UDP' }[f.proto || 'tcp'] ?? '';
  const host = f.host?.includes(':') ? `[${f.host}]` : f.host;
  const to = host ? `${host}:${f.target || f.listen}` : f.target;
  return `${f.listen}${to ? ` → ${to}` : ''} ${proto}`.trim();
}

// fitToKind makes preset ports something the tunnel carries: BackPack takes no ESP, v1 takes UDP only
// beside TCP, its udp transport UDP alone, and v2's HTTPS transports TCP alone.
export function fitToKind(
  forwards: PortForward[],
  kind: string,
  transport = '',
  more: PortListMore = {},
): PortForward[] {
  if (!isBackPack(kind)) return forwards;
  const shape = shapeOf(kind, transport, more);
  if (!onV1(shape) && protocolOf(protocolId(shape))?.tcpOnly) {
    return forwards
      .filter((f) => f.proto === 'tcp' || f.proto === 'both')
      .map((f) => ({ ...f, proto: 'tcp' }));
  }
  if (kind === 'reverse' && transport === 'udp') {
    return forwards
      .filter((f) => f.proto === 'udp' || f.proto === 'both')
      .map((f) => ({ ...f, proto: 'udp' }));
  }
  return forwards
    .filter((f) => f.proto !== 'esp')
    .map((f) => (f.proto === 'udp' && !carriesUDPAlone(shape) ? { ...f, proto: 'both' } : f));
}

// addPorts appends to a list the forwards it does not hold yet, as the admin would type them.
export function addPorts(
  text: string,
  add: PortForward[],
  kind: string,
  transport = '',
  more: PortListMore = {},
): string {
  const parsed = parsePortList(text, '');
  const have = 'forwards' in parsed ? parsed.forwards : [];
  const key = (f: PortForward) => `${f.listen}/${f.proto ?? 'tcp'}`;
  const fresh = fitToKind(add, kind, transport, more).filter(
    (f) => !have.some((h) => key(h) === key(f)),
  );
  if (fresh.length === 0) return text;
  const head = text.trim().replace(/[,;\s]+$/, '');
  return head === '' ? formatPortList(fresh) : `${head}, ${formatPortList(fresh)}`;
}

// portCount is how many ports the forwards listen on; ESP has none, nor has one that is off.
export function portCount(forwards: PortForward[]): number {
  let n = 0;
  for (const f of forwards) {
    if (f.proto === 'esp' || f.off) continue;
    const [low, high] = f.listen.split('-').map(Number);
    n += (high ?? low) - low + 1;
  }
  return n;
}

// returnPort is where the second tunnel carrying a reverse tunnel's client end ports listens.
export const returnPort = (port: number) => (port < 65535 ? port + 1 : port - 1);

export interface PortSet {
  labelKey?: string;
  label?: string;
  forwards: PortForward[];
}

const tcp = (listen: string): PortForward => ({ listen, proto: 'tcp' });

// Ports commonly put behind a relay; CDN ports are the ones Cloudflare proxies.
export const COMMON_PORT_SETS: PortSet[] = [
  { labelKey: 'pages.tunnels.setWeb', forwards: [tcp('80'), tcp('443')] },
  {
    labelKey: 'pages.tunnels.setCdnTls',
    forwards: ['443', '2053', '2083', '2087', '2096', '8443'].map(tcp),
  },
  {
    labelKey: 'pages.tunnels.setCdnHttp',
    forwards: ['80', '8080', '8880', '2052', '2082', '2086', '2095'].map(tcp),
  },
  { label: 'OpenVPN (1194)', forwards: [{ listen: '1194', proto: 'both' }] },
  { label: 'WireGuard (51820)', forwards: [{ listen: '51820', proto: 'udp' }] },
  {
    labelKey: 'pages.tunnels.l2tpPreset',
    forwards: [
      { listen: '500', proto: 'udp' },
      { listen: '4500', proto: 'udp' },
      { listen: '', proto: 'esp' },
    ],
  },
];

// inboundFamily groups the panel's inbounds as the form offers them.
export function inboundFamily(protocol: string): string {
  switch (protocol) {
    case 'openvpn':
      return 'OpenVPN';
    case 'wireguard':
    case 'amneziawg':
      return 'WireGuard';
    case 'l2tp':
      return 'L2TP/IPsec';
    case 'browser':
      return 'Browser';
    default:
      return 'Xray';
  }
}

// freePort puts free in the place of a port that is taken: 443 becomes 8443:443, so that what waits
// behind the tunnel stays where it is. A port inside a range is left to the admin.
export function freePort(text: string, taken: number, free: number): string | null {
  const parsed = parsePortList(text, '');
  if (!('forwards' in parsed)) return null;
  const at = parsed.forwards.findIndex((f) => !f.off && f.listen === `${taken}`);
  if (at < 0) return null;
  return formatPortList(
    parsed.forwards.map((f, i) =>
      i === at ? { ...f, listen: `${free}`, target: f.target || f.listen } : f,
    ),
  );
}
