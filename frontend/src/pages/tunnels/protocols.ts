import type { TunnelSettings } from '@/generated/types';

// The form's twin of internal/tunnel/engine_v2.go: both are held to
// internal/tunnel/testdata/protocols-v2.json, so an option the form offers is one the engine takes.

export const ENGINE_V2 = 2;

export type ProtocolFamily =
  | 'tcp'
  | 'https'
  | 'udp'
  | 'packet'
  | 'link'
  | 'experimental'
  | 'kernel';

export const PROTOCOL_FAMILIES: ProtocolFamily[] = [
  'tcp',
  'https',
  'udp',
  'packet',
  'link',
  'experimental',
  'kernel',
];

export interface Protocol {
  // id is reverse:<transport> or l3:<carrier>, or a kernel link's kind.
  id: string;
  family: ProtocolFamily;
  label: string;
  // dialer is the only end that can connect; usual is the one a new tunnel takes when either can.
  dialer?: 'client' | 'server';
  usual?: 'client' | 'server';
  // bothAddrs protocols are set up with each server's address on the other.
  bothAddrs?: boolean;
  listens?: 'tcp' | 'udp' | 'both';
  encryptions?: string[];
  splash?: boolean;
  tls?: boolean;
  stripe?: boolean;
  proxy?: boolean;
  fec?: boolean;
  tcpOnly?: boolean;
  // helpers are the programs the relay end and the client end run beside BackPack.
  helpers?: [string, string];
  interface?: boolean;
  mtu?: [number, number];
}

const SHAPED = ['stealth', 'stealth+'];
const DRESSED = ['stealth', 'stealth+', 'scrap'];

const reverse = (name: string, family: ProtocolFamily, more: Partial<Protocol> = {}): Protocol => ({
  id: `reverse:${name}`,
  family,
  label: name,
  dialer: 'client',
  listens: 'tcp',
  proxy: true,
  ...more,
});

const link = (name: string, label: string, more: Partial<Protocol>): Protocol => ({
  id: `l3:${name}`,
  family: 'link',
  label,
  interface: true,
  mtu: [576, 9000],
  ...more,
});

// In the order the form offers them, the one to start with first.
export const PROTOCOLS: Protocol[] = [
  reverse('tcpmux', 'tcp', {
    encryptions: DRESSED,
    splash: true,
    stripe: true,
  }),
  reverse('tcp', 'tcp', { encryptions: DRESSED, splash: true, stripe: true }),
  reverse('stealth', 'tcp'),
  reverse('wsmux', 'tcp', { encryptions: SHAPED, splash: true }),
  reverse('ws', 'tcp', { encryptions: SHAPED, splash: true, proxy: undefined }),
  reverse('wssmux', 'https', { encryptions: SHAPED, splash: true, tls: true }),
  reverse('wss', 'https', {
    encryptions: SHAPED,
    splash: true,
    tls: true,
    proxy: undefined,
  }),
  reverse('native', 'https', {
    encryptions: SHAPED,
    tcpOnly: true,
    helpers: ['sing-box', 'naive'],
  }),
  reverse('xhttp', 'https', {
    encryptions: SHAPED,
    tcpOnly: true,
    helpers: ['xray', 'xray'],
  }),
  reverse('vision', 'https', {
    encryptions: SHAPED,
    tcpOnly: true,
    helpers: ['xray', 'xray'],
  }),
  reverse('kcp', 'udp', { listens: 'udp', fec: true }),
  reverse('quic', 'udp', { listens: 'udp' }),
  reverse('udp', 'udp', { listens: 'both', proxy: undefined }),
  reverse('pck', 'packet'),
  {
    id: 'l3:pck',
    family: 'packet',
    label: 'pck direct',
    dialer: 'server',
    listens: 'tcp',
  },
  reverse('xdi', 'packet', { listens: 'udp' }),
  link('awg', 'AmneziaWG', {
    usual: 'client',
    listens: 'udp',
    mtu: [1280, 1380],
  }),
  link('masque', 'MASQUE', { dialer: 'client', listens: 'udp', fec: true }),
  link('sni', 'sni', { usual: 'server', listens: 'tcp', fec: true }),
  link('xdi', 'xdi direct', { usual: 'server', listens: 'udp', fec: true }),
  link('spoof', 'spoof', {
    usual: 'server',
    bothAddrs: true,
    listens: 'udp',
    fec: true,
  }),
  reverse('sudoku', 'experimental', { stripe: true }),
  reverse('ledger', 'experimental', { stripe: true }),
  reverse('tide', 'experimental'),
  reverse('chameleon', 'experimental', { stripe: true }),
  {
    id: 'gre',
    family: 'kernel',
    label: 'GRE',
    bothAddrs: true,
    interface: true,
  },
  {
    id: 'gretap',
    family: 'kernel',
    label: 'GRETAP',
    bothAddrs: true,
    interface: true,
  },
  {
    id: 'ipip',
    family: 'kernel',
    label: 'IPIP',
    bothAddrs: true,
    interface: true,
  },
  {
    id: 'sit',
    family: 'kernel',
    label: 'SIT',
    bothAddrs: true,
    interface: true,
  },
  {
    id: 'ip6gre',
    family: 'kernel',
    label: 'IP6GRE',
    bothAddrs: true,
    interface: true,
  },
  {
    id: 'ip6gretap',
    family: 'kernel',
    label: 'IP6GRETAP',
    bothAddrs: true,
    interface: true,
  },
  link('fou-gre', 'GRE + FOU', {
    family: 'kernel',
    usual: 'server',
    bothAddrs: true,
    listens: 'udp',
  }),
  link('gue-ipip', 'IPIP + GUE', {
    family: 'kernel',
    usual: 'server',
    bothAddrs: true,
    listens: 'udp',
  }),
  link('xgre', 'xGRE', { family: 'kernel', usual: 'server', bothAddrs: true }),
];

const byId = new Map(PROTOCOLS.map((p) => [p.id, p]));

export const protocolOf = (id: string): Protocol | undefined => byId.get(id);

type Shape = { kind: string; settings: TunnelSettings };

// protocolId names what carries a tunnel, whichever BackPack release it runs on.
export function protocolId({ kind, settings: s }: Shape): string {
  if (kind === 'reverse') return `reverse:${s.transport ?? ''}`;
  if (kind === 'l3') return `l3:${s.carrier ?? ''}`;
  return kind;
}

const isBackPack = (kind: string) => kind === 'reverse' || kind === 'l3';

// onV1 tells a tunnel still on BackPack 1.8.5, which has protocols and rules of its own.
export const onV1 = ({ kind, settings }: Shape): boolean =>
  isBackPack(kind) && settings.engine !== ENGINE_V2;

// mapsPorts tells a tunnel whose ports BackPack itself carries to the far end's 127.0.0.1 from one
// with an interface and addresses on both ends.
export const mapsPorts = (t: Shape): boolean =>
  t.kind === 'reverse' || (t.kind === 'l3' && !onV1(t) && t.settings.carrier === 'pck');

// labelOfId names a protocol as lists show it: tcpmux, AmneziaWG, GRE, or L3 udp from BackPack 1.
export function labelOfId(id: string, v1 = false): string {
  const [kind, name] = id.split(':');
  if (!v1) return byId.get(id)?.label ?? name ?? kind;
  return kind === 'l3' ? `L3 ${name}` : name;
}

export const protocolLabel = (t: Shape): string => labelOfId(protocolId(t), onV1(t));

// carriesUDPAlone tells whether a port can be forwarded for UDP without TCP: BackPack 2 can, but for
// AmneziaWG and the links it leaves to the kernel.
export const carriesUDPAlone = (t: Shape): boolean =>
  isBackPack(t.kind) &&
  !onV1(t) &&
  !['awg', 'fou-gre', 'gue-ipip', 'xgre'].includes(
    t.kind === 'l3' ? (t.settings.carrier ?? '') : '',
  );
