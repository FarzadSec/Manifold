import type {
  PathStatus,
  PortForward,
  TunnelGroupView,
  TunnelHistorySample,
  TunnelStateChange,
  TunnelStatus,
  TunnelView,
} from '@/generated/types';
import { activeMembers } from '@/pages/tunnels/groupMembers';
import { mapsPorts, onV1, protocolId, protocolLabel, protocolOf } from '@/pages/tunnels/protocols';
import { isKernel } from '@/pages/tunnels/tunnelInfo';

export type Health = 'up' | 'degraded' | 'down' | 'connecting' | 'disabled';

export interface HealthPalette {
  up: string;
  degraded: string;
  down: string;
  connecting: string;
  disabled: string;
}

// The palette follows the theme's own status colours, so a theme change recolours the graph.
export function healthPalette(token: {
  colorSuccess: string;
  colorWarning: string;
  colorError: string;
  colorInfo: string;
  colorTextQuaternary: string;
}): HealthPalette {
  return {
    up: token.colorSuccess,
    degraded: token.colorWarning,
    down: token.colorError,
    connecting: token.colorInfo,
    disabled: token.colorTextQuaternary,
  };
}

export function healthOfState(enable: boolean, state?: string): Health {
  if (!enable || state === 'disabled') return 'disabled';
  switch (state) {
    case 'up':
    case 'degraded':
    case 'down':
      return state;
    case 'error':
      return 'down';
    default:
      return 'connecting';
  }
}

const pathAnswers = (p: PathStatus) => p.state === 'up' || p.state === 'degraded';

// An end stays up while any of its protocols answers, so the ones that stopped are named here:
// every path not fully up, on an end that still carries something.
export function failingPaths(status?: TunnelStatus | null): PathStatus[] {
  const paths = status?.paths ?? [];
  if (!paths.some(pathAnswers)) return [];
  return paths.filter((p) => p.state !== 'up');
}

// An up end with a protocol down or degraded shows as degraded: users of that protocol see it.
export function healthOf(t: TunnelView): Health {
  const h = healthOfState(t.enable, t.status?.state);
  return h === 'up' && failingPaths(t.status).length > 0 ? 'degraded' : h;
}

// pathSummary reads like "UDP 42 ms · TCP down"; stateName translates a state.
export function pathSummary(
  status: TunnelStatus | null | undefined,
  stateName: (state: string) => string,
): string {
  return (status?.paths ?? [])
    .map((p) =>
      pathAnswers(p)
        ? `${p.proto.toUpperCase()} ${p.latencyMs.toFixed(0)} ms`
        : `${p.proto.toUpperCase()} ${stateName(p.state)}`,
    )
    .join(' · ');
}

const HEALTH_RANK: Record<Health, number> = {
  disabled: 0,
  up: 1,
  connecting: 2,
  degraded: 3,
  down: 4,
};

export function worstHealth(list: Health[]): Health {
  return list.reduce<Health>(
    (worst, h) => (HEALTH_RANK[h] > HEALTH_RANK[worst] ? h : worst),
    'disabled',
  );
}

// hostOf drops the port of "host:port" and the brackets of "[v6]:port".
export function hostOf(address?: string): string {
  const a = (address ?? '').trim();
  if (!a) return '';
  if (a.startsWith('[')) return a.slice(1, a.indexOf(']') > 0 ? a.indexOf(']') : undefined);
  const colons = a.split(':').length - 1;
  return colons === 1 ? a.slice(0, a.indexOf(':')) : a;
}

// The other server: the address this end dials, else the one that dialled it.
export function peerHostOf(t: TunnelView): string {
  return hostOf(t.settings.remoteAddr) || hostOf(t.status?.peer);
}

export function edgeLabel(t: TunnelView): string {
  if (!isKernel(t.kind) && !onV1(t)) return protocolLabel(t);
  if (t.kind === 'reverse') return (t.settings.transport || 'reverse').toUpperCase();
  if (t.kind === 'l3') return `L3 · ${(t.settings.carrier || 'udp').toUpperCase()}`;
  return t.kind.toUpperCase();
}

export interface PeerNode {
  key: string;
  host: string;
  tunnels: TunnelView[];
  health: Health;
}

export interface Cluster {
  group: TunnelGroupView;
  peerKeys: string[];
  // The members the group sends its ports to now.
  active: number[];
}

export interface Topology {
  peers: PeerNode[];
  clusters: Cluster[];
}

// Groups placed on another relay are not run here, so they draw no cluster.
export function localGroups(groups: TunnelGroupView[]): TunnelGroupView[] {
  return groups.filter((g) => g.relayId === 0);
}

// buildTopology gives one node per other server and puts the servers of one group side by side.
export function buildTopology(tunnels: TunnelView[], groups: TunnelGroupView[]): Topology {
  const byKey = new Map<string, PeerNode>();
  for (const t of tunnels) {
    const host = peerHostOf(t);
    const key = host ? `host:${host}` : `tunnel:${t.id}`;
    const node = byKey.get(key) ?? { key, host, tunnels: [], health: 'disabled' as Health };
    node.tunnels.push(t);
    byKey.set(key, node);
  }
  for (const node of byKey.values()) node.health = worstHealth(node.tunnels.map(healthOf));

  const keyOfTunnel = new Map<number, string>();
  for (const node of byKey.values()) for (const t of node.tunnels) keyOfTunnel.set(t.id, node.key);

  const ordered: string[] = [];
  const clusters: Cluster[] = [];
  for (const group of [...localGroups(groups)].sort((a, b) => a.id - b.id)) {
    const ids = [...group.members, ...(group.backups ?? [])];
    const peerKeys: string[] = [];
    for (const id of ids) {
      const key = keyOfTunnel.get(id);
      if (key && !peerKeys.includes(key)) peerKeys.push(key);
    }
    for (const key of peerKeys) if (!ordered.includes(key)) ordered.push(key);
    clusters.push({
      group,
      peerKeys,
      active: group.enable
        ? activeMembers(
            group.mode,
            group.members,
            group.backups ?? [],
            tunnels,
            group.draining ?? [],
          )
        : [],
    });
  }
  for (const key of byKey.keys()) if (!ordered.includes(key)) ordered.push(key);
  return { peers: ordered.map((key) => byKey.get(key)!), clusters };
}

export type PortSource = 'forward' | 'group' | 'carrier';

export interface PortRow {
  key: string;
  listen: string;
  proto: string;
  source: PortSource;
  name: string;
  // Where the port goes on the other end, or the member tunnels of a group.
  target: string;
  health: Health;
  tunnelId?: number;
  groupId?: number;
}

// Exposed mirrors tunnel.Tunnel.Exposed: a server end listens on its forwards, a client end on its
// reverse forwards.
function exposed(t: TunnelView): PortForward[] {
  const all = (t.role === 'server' ? t.settings.forwards : t.settings.reverseForwards) ?? [];
  return all.filter((f) => !f.off);
}

function carrierPort(t: TunnelView): { port: number; proto: string } | null {
  const s = t.settings;
  if (!s.port) return null;
  const v2 = onV1(t) ? undefined : protocolOf(protocolId(t));
  if (v2) {
    const waits = v2.bothAddrs || (s.dialer !== t.role && !isKernel(t.kind));
    return v2.listens && waits ? { port: s.port, proto: v2.listens } : null;
  }
  if (t.kind === 'reverse' && t.role === 'server') {
    return {
      port: s.port,
      proto: ['kcp', 'quic', 'udp'].includes(s.transport ?? '') ? 'udp' : 'tcp',
    };
  }
  if (t.kind === 'l3' && s.dialer !== t.role) {
    return { port: s.port, proto: s.carrier === 'pck' || s.carrier === 'sni' ? 'tcp' : 'udp' };
  }
  return null;
}

function firstPort(listen: string): number {
  const n = Number.parseInt(listen, 10);
  return Number.isFinite(n) ? n : Number.MAX_SAFE_INTEGER;
}

function forwardProto(f: PortForward): string {
  return (f.proto || 'tcp').toLowerCase();
}

// The other end's address for a forward: its tunnel address on a link, itself on a reverse tunnel.
function forwardTarget(t: TunnelView, f: PortForward): string {
  const port = f.target || f.listen;
  if (forwardProto(f) === 'esp') return hostOf(t.settings.peerIp) || t.name;
  if (f.host) return f.host.includes(':') ? `[${f.host}]:${port}` : `${f.host}:${port}`;
  const host = mapsPorts(t) ? '' : hostOf(t.settings.peerIp);
  return host ? `${host}:${port}` : `:${port}`;
}

// A group is as well as the tunnels it sends to now, and down when none of them answers.
export function groupHealth(g: TunnelGroupView, tunnels: TunnelView[]): Health {
  if (!g.enable) return 'disabled';
  const byId = new Map(tunnels.map((t) => [t.id, t]));
  const active = activeMembers(g.mode, g.members, g.backups ?? [], tunnels, g.draining ?? [])
    .map((id) => byId.get(id))
    .filter((t): t is TunnelView => !!t)
    .map(healthOf)
    .filter((h) => h === 'up' || h === 'degraded');
  return active.length ? worstHealth(active) : 'down';
}

// portMap lists every port this server answers on for its tunnels: the forwards, the groups' shared
// ports and the ports the BackPack tunnels themselves wait on.
export function portMap(tunnels: TunnelView[], groups: TunnelGroupView[]): PortRow[] {
  const rows: PortRow[] = [];
  for (const t of tunnels) {
    const health = healthOf(t);
    const carrier = carrierPort(t);
    if (carrier) {
      rows.push({
        key: `c${t.id}`,
        listen: String(carrier.port),
        proto: carrier.proto,
        source: 'carrier',
        name: t.name,
        target: edgeLabel(t),
        health,
        tunnelId: t.id,
      });
    }
    exposed(t).forEach((f, i) => {
      rows.push({
        key: `f${t.id}-${i}`,
        listen: forwardProto(f) === 'esp' ? '' : f.listen,
        proto: forwardProto(f),
        source: 'forward',
        name: t.name,
        target: forwardTarget(t, f),
        health,
        tunnelId: t.id,
      });
    });
  }
  const names = new Map(tunnels.map((t) => [t.id, t]));
  for (const g of localGroups(groups)) {
    const members = g.members.map((id) => names.get(id));
    const health = groupHealth(g, tunnels);
    (g.forwards ?? [])
      .filter((f) => !f.off)
      .forEach((f, i) => {
        rows.push({
          key: `g${g.id}-${i}`,
          listen: forwardProto(f) === 'esp' ? '' : f.listen,
          proto: forwardProto(f),
          source: 'group',
          name: g.name,
          target: members.map((m, j) => m?.name ?? `#${g.members[j]}`).join(', '),
          health,
          groupId: g.id,
        });
      });
  }
  return rows.sort(
    (a, b) => firstPort(a.listen) - firstPort(b.listen) || a.key.localeCompare(b.key),
  );
}

export interface TunnelSeries {
  rx: (number | null)[];
  tx: (number | null)[];
  latency: (number | null)[];
  loss: (number | null)[];
}

export interface DerivedHistory {
  // The end of each interval between two samples; every series is aligned with it.
  times: number[];
  tunnels: Map<number, TunnelSeries>;
  total: { rx: number[]; tx: number[] };
}

function measured(st?: TunnelStatus): boolean {
  return !!st && (st.state === 'up' || st.state === 'degraded' || st.state === 'down');
}

function rate(now: number, before: number, seconds: number): number | null {
  // A counter that went back is a restarted tunnel: that interval has no rate.
  if (seconds <= 0 || now < before) return null;
  return (now - before) / seconds;
}

// deriveHistory turns the sampled byte counters into rates per interval, so a coarse span gives
// each interval's mean rate rather than a point reading.
export function deriveHistory(samples: TunnelHistorySample[]): DerivedHistory {
  const ids = new Set<number>();
  for (const s of samples) for (const st of s.statuses) ids.add(st.id);
  const tunnels = new Map<number, TunnelSeries>();
  for (const id of ids) tunnels.set(id, { rx: [], tx: [], latency: [], loss: [] });
  const times: number[] = [];
  const total = { rx: [] as number[], tx: [] as number[] };

  for (let i = 1; i < samples.length; i++) {
    const prev = new Map(samples[i - 1].statuses.map((st) => [st.id, st]));
    const cur = new Map(samples[i].statuses.map((st) => [st.id, st]));
    const seconds = (samples[i].t - samples[i - 1].t) / 1000;
    times.push(samples[i].t);
    let rxSum = 0;
    let txSum = 0;
    for (const [id, series] of tunnels) {
      const a = prev.get(id);
      const b = cur.get(id);
      const rx = a && b ? rate(b.rxBytes, a.rxBytes, seconds) : null;
      const tx = a && b ? rate(b.txBytes, a.txBytes, seconds) : null;
      series.rx.push(rx);
      series.tx.push(tx);
      rxSum += rx ?? 0;
      txSum += tx ?? 0;
      const live = measured(b) && b!.state !== 'down';
      series.latency.push(live && b!.latencyMs > 0 ? b!.latencyMs : null);
      series.loss.push(measured(b) ? b!.loss : null);
    }
    total.rx.push(rxSum);
    total.tx.push(txSum);
  }
  return { times, tunnels, total };
}

export function lastValue(values: (number | null)[]): number {
  for (let i = values.length - 1; i >= 0; i--) {
    const v = values[i];
    if (v != null) return v;
  }
  return 0;
}

export type AlertLevel = 'error' | 'warning' | 'info';

export interface RelayAlert {
  key: string;
  level: AlertLevel;
  tunnel: TunnelView;
  health: Health;
}

const ALERT_LEVEL: Partial<Record<Health, AlertLevel>> = {
  down: 'error',
  degraded: 'warning',
  connecting: 'info',
};

// The tunnels that need a look, the ones that carry nothing first.
export function tunnelAlerts(tunnels: TunnelView[]): RelayAlert[] {
  const order: AlertLevel[] = ['error', 'warning', 'info'];
  return tunnels
    .flatMap((t) => {
      const health = healthOf(t);
      const level = ALERT_LEVEL[health];
      return level ? [{ key: `t${t.id}`, level, tunnel: t, health }] : [];
    })
    .sort((a, b) => order.indexOf(a.level) - order.indexOf(b.level) || a.tunnel.id - b.tunnel.id);
}

export function recentChanges(changes: TunnelStateChange[], limit: number): TunnelStateChange[] {
  return [...changes].sort((a, b) => b.t - a.t).slice(0, limit);
}

// probeHistory is each protocol's round trip at deriveHistory's moments, null while that path
// does not answer, for the protocols the end's statuses carry at all.
export function probeHistory(
  samples: TunnelHistorySample[],
  id: number,
): Record<string, (number | null)[]> {
  const out: Record<string, (number | null)[]> = {};
  samples.slice(1).forEach((s, i) => {
    for (const p of s.statuses.find((st) => st.id === id)?.paths ?? []) {
      const series = (out[p.proto] ??= Array<number | null>(samples.length - 1).fill(null));
      series[i] = pathAnswers(p) ? p.latencyMs : null;
    }
  });
  return out;
}

// A chart line holds its last reading across a gap rather than dropping to zero, which would
// read as a perfect link; before the first reading there is nothing to hold.
export function holdGaps(values: (number | null)[]): number[] {
  let last = 0;
  return values.map((v) => (v == null ? last : (last = v)));
}

// The links' mean latency and their worst loss at each moment, over the ends that answered.
export function combinedQuality(history: DerivedHistory): {
  latency: (number | null)[];
  loss: (number | null)[];
} {
  const latency: (number | null)[] = [];
  const loss: (number | null)[] = [];
  history.times.forEach((_, i) => {
    const lat: number[] = [];
    const lost: number[] = [];
    for (const s of history.tunnels.values()) {
      // A down end loses everything; the alerts say so, and the line keeps to the ends that answer.
      if (s.latency[i] == null) continue;
      lat.push(s.latency[i]!);
      if (s.loss[i] != null) lost.push(s.loss[i]!);
    }
    latency.push(lat.length ? lat.reduce((a, b) => a + b, 0) / lat.length : null);
    loss.push(lost.length ? Math.max(...lost) : null);
  });
  return { latency, loss };
}

// Rates are additive, so an interval with no reading counts as nothing carried.
export const zeroGaps = (values: (number | null)[]): number[] => values.map((v) => v ?? 0);
