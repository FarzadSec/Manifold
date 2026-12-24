import type { PortForward } from '@/generated/types';

import { ENGINE_V2, protocolOf } from './protocols';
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

const isBackPack = (kind: string) => kind === 'reverse' || kind === 'l3';

// PortListMore is what else of a tunnel's settings its port list depends on.
export interface PortListMore {
  engine?: number;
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
    if ((f.proto ?? '').trim().toLowerCase() === 'esp') {
      if (isBackPack(kind)) throw new ListError('espKernel');
      if (esp) throw new ListError('espTwice');
      esp = true;
      out.push({ listen: '', proto: 'esp' });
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
    const remapped = target.low !== listen.low || target.high !== listen.high;
    if (isKernel(kind) && listen.low !== listen.high && remapped) {
      throw new ListError('kernelRemap', { range: rangeText(listen) });
    }
    let proto = (f.proto ?? '').trim().toLowerCase() || 'tcp';
    if (!['tcp', 'udp', 'both'].includes(proto)) {
      throw new ListError('badProto', { proto: f.proto ?? '' });
    }
    if (udpTransport && proto === 'tcp') {
      throw new ListError('udpTransport', { port: rangeText(listen) });
    } else if (udpTransport) {
      proto = 'udp';
    } else if (isBackPack(kind) && proto === 'udp' && more.engine !== ENGINE_V2) {
      throw new ListError('udpAlone');
    }
    const count = listen.high - listen.low + 1;
    if (isBackPack(kind) && count > BACKPACK_RANGE_MAX) {
      throw new ListError('rangeTooLong', {
        count: `${count}`,
        range: rangeText(listen),
      });
    }
    total += count;
    if (isBackPack(kind) && total > BACKPACK_PORTS_MAX) {
      throw new ListError('tooMany', { count: `${total}` });
    }
    for (const s of seen) {
      const overlaps = s.r.low <= listen.high && listen.low <= s.r.high;
      if (overlaps && (s.proto === proto || s.proto === 'both' || proto === 'both')) {
        throw new ListError('twice', { port: rangeText(listen) });
      }
    }
    seen.push({ r: listen, proto });
    const fw: PortForward = { listen: rangeText(listen), proto };
    if (remapped) fw.target = rangeText(target);
    out.push(fw);
  }
  return out;
}

// parsePortList reads items such as 443, 2053-2096/both, 51820/udp, 443:2096 or esp,
// apart by commas, spaces or lines, for a tunnel of kind ('' checks no kind's limits).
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
      const slash = item.indexOf('/');
      const ports = slash < 0 ? item : item.slice(0, slash);
      const proto = slash < 0 ? '' : item.slice(slash + 1).toLowerCase();
      if (ports.toLowerCase() === 'esp' && slash < 0) {
        rows.push({ listen: '', proto: 'esp' });
        continue;
      }
      if (proto === 'esp') throw new ListError('espPort', { text: item });
      if (slash >= 0 && !['tcp', 'udp', 'both'].includes(proto)) {
        throw new ListError('badProto', { proto });
      }
      const mapping = ports.replace('=', ':');
      const colon = mapping.indexOf(':');
      const listen = colon < 0 ? mapping : mapping.slice(0, colon);
      const target = colon < 0 ? '' : mapping.slice(colon + 1);
      parsePorts(listen);
      if (colon >= 0) parsePorts(target);
      rows.push({ listen, target, proto });
    }
    return { forwards: normalizeForwards(kind, transport, more, rows) };
  } catch (err) {
    if (err instanceof ListError) return { error: { key: err.key, params: err.params } };
    throw err;
  }
}

// formatPortList writes forwards back as parsePortList reads them.
export function formatPortList(forwards: PortForward[]): string {
  return forwards
    .map((f) => {
      if (f.proto === 'esp') return 'esp';
      let item = f.listen;
      if (f.target && f.target !== f.listen) item += `:${f.target}`;
      if (f.proto && f.proto !== 'tcp') item += `/${f.proto}`;
      return item;
    })
    .join(', ');
}

// fitToKind makes preset ports something the tunnel carries: BackPack takes no ESP, v1 takes UDP only
// beside TCP, its udp transport UDP alone, and v2's HTTPS transports TCP alone.
export function fitToKind(
  forwards: PortForward[],
  kind: string,
  transport = '',
  engine = 0,
): PortForward[] {
  if (!isBackPack(kind)) return forwards;
  if (engine === ENGINE_V2 && protocolOf(`${kind}:${transport}`)?.tcpOnly) {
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
    .map((f) => (f.proto === 'udp' && engine !== ENGINE_V2 ? { ...f, proto: 'both' } : f));
}

// addPorts appends to a list the forwards it does not hold yet, as the admin would type them.
export function addPorts(
  text: string,
  add: PortForward[],
  kind: string,
  transport = '',
  engine = 0,
): string {
  const parsed = parsePortList(text, '');
  const have = 'forwards' in parsed ? parsed.forwards : [];
  const key = (f: PortForward) => `${f.listen}/${f.proto ?? 'tcp'}`;
  const fresh = fitToKind(add, kind, transport, engine).filter(
    (f) => !have.some((h) => key(h) === key(f)),
  );
  if (fresh.length === 0) return text;
  const head = text.trim().replace(/[,;\s]+$/, '');
  return head === '' ? formatPortList(fresh) : `${head}, ${formatPortList(fresh)}`;
}

// portCount is how many ports the forwards listen on; ESP has none.
export function portCount(forwards: PortForward[]): number {
  let n = 0;
  for (const f of forwards) {
    if (f.proto === 'esp') continue;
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
    default:
      return 'Xray';
  }
}
