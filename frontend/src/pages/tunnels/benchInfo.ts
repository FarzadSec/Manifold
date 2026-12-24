import type {
  BenchCandidate,
  BenchPath,
  BenchResult,
  BenchTuning,
  TunnelBenchReport,
  TunnelRelay,
  TunnelRequest,
} from '@/generated/types';
import { ENGINE_V2, protocolOf } from './protocols';
import { tunnelLabel } from './tunnelInfo';

export type BenchFamily = 'kernel' | 'reverse' | 'l3';

export const BENCH_FAMILIES: BenchFamily[] = ['kernel', 'reverse', 'l3'];

export function benchFamily(kind: string): BenchFamily {
  if (kind === 'reverse') return 'reverse';
  if (kind === 'l3') return 'l3';
  return 'kernel';
}

// benchName is what the form and the tunnel list call the tunnel a candidate would become.
export const benchName = (
  c: Pick<BenchCandidate, 'kind' | 'transport' | 'carrier' | 'engine'>,
): string =>
  tunnelLabel({
    kind: c.kind,
    settings: { engine: c.engine, transport: c.transport, carrier: c.carrier },
  });

// A candidate as its key names it, for a candidate under way that has no result yet.
export function candidateFromKey(key: string): BenchCandidate {
  const [kind, variant, dialer] = key.split(':');
  const engine = protocolOf(`${kind}:${variant}`) ? ENGINE_V2 : 0;
  if (kind === 'reverse') return { key, kind, transport: variant, engine };
  if (kind === 'l3') return { key, kind, carrier: variant, dialer, engine };
  return { key, kind };
}

// What a result list is ordered by: every inbound, those over TCP, or those over UDP.
export type BenchView = 'all' | 'tcp' | 'udp';

export function viewScore(r: BenchResult, view: BenchView): number {
  if (view === 'tcp') return r.tcpScore;
  return view === 'udp' ? r.udpScore : r.score;
}

export interface RankedResult {
  rank: number;
  result: BenchResult;
}

// The working results of a view, best first; the test's own order settles equal scores, and
// equal scores share a rank.
export function rankBenchResults(results: BenchResult[], view: BenchView): RankedResult[] {
  const rows = results
    .filter((r) => r.state === 'ok' && viewScore(r, view) > 0)
    .map((result, at) => ({ result, at }))
    .sort((a, b) => viewScore(b.result, view) - viewScore(a.result, view) || a.at - b.at)
    .map(({ result }) => result);
  const ranked: RankedResult[] = [];
  rows.forEach((result, i) => {
    const before = ranked[i - 1];
    const tied = before && viewScore(before.result, view) === viewScore(result, view);
    ranked.push({ rank: tied ? before.rank : i + 1, result });
  });
  return ranked;
}

export interface FaultGroup {
  key: string;
  state: string;
  reason: string;
  // where is the role, client or server, of the server the fault is on; '' for the path.
  where: string;
  outer: string;
  results: BenchResult[];
}

// What a candidate looks like on the way, which decides what a filter does to it.
export function benchOuter(c: Pick<BenchCandidate, 'kind' | 'transport' | 'carrier'>): string {
  const name = c.transport || c.carrier || '';
  if (benchFamily(c.kind) === 'kernel' || name === 'xgre') return 'ip';
  if (name === 'xdi') return 'icmp';
  return ['kcp', 'quic', 'udp', 'masque', 'awg', 'fou-gre', 'gue-ipip'].includes(name)
    ? 'udp'
    : 'tcp';
}

// Failed and skipped results that share a cause are told once, with their names together.
export function groupBenchFaults(results: BenchResult[]): FaultGroup[] {
  const groups = new Map<string, FaultGroup>();
  for (const r of results) {
    if (r.state !== 'failed' && r.state !== 'skipped') continue;
    const reason = r.reason || 'unknown';
    const outer = reason === 'noAnswer' ? benchOuter(r) : '';
    const key = [r.state, reason, r.where ?? '', outer].join(':');
    const group = groups.get(key) ?? {
      key,
      state: r.state,
      reason,
      where: r.where ?? '',
      outer,
      results: [],
    };
    group.results.push(r);
    groups.set(key, group);
  }
  return [...groups.values()].sort((a, b) => a.state.localeCompare(b.state));
}

// The settings that differ from a kind's own defaults, as short labels.
export function tuningLabels(t: BenchTuning): string[] {
  const out: string[] = [];
  if (t.mtu) out.push(`MTU ${t.mtu}`);
  if (t.preset) out.push(t.preset);
  if (t.encryption) out.push(t.encryption);
  if (t.stripe) out.push(`stripe ×${t.stripe}`);
  if (t.fecParity) out.push(`FEC ${t.fecData}+${t.fecParity}`);
  return out;
}

// This server's end of a result as the tunnel form opens it, for an admin who wants to change
// more than the name and the ports.
export function resultToRequest(
  r: BenchResult,
  report: Pick<TunnelBenchReport, 'role' | 'peer' | 'peerAddr4' | 'peerAddr6'>,
  name: string,
): TunnelRequest {
  const six = r.kind.startsWith('ip6');
  const settings: TunnelRequest['settings'] = {
    forwards: [],
    nat: 'masquerade',
    remoteAddr: (six ? report.peerAddr6 : report.peerAddr4) || report.peer,
  };
  const set = <K extends keyof TunnelRequest['settings']>(
    key: K,
    value: TunnelRequest['settings'][K] | undefined,
  ) => {
    if (value) settings[key] = value;
  };
  set('transport', r.transport);
  set('carrier', r.carrier);
  set('dialer', r.dialer);
  set('engine', r.engine);
  set('mtu', r.mtu);
  set('preset', r.preset);
  set('encryption', r.encryption);
  set('stripe', r.stripe);
  set('fecData', r.fecData);
  set('fecParity', r.fecParity);
  return { name, kind: r.kind, role: report.role, enable: true, relayId: 0, settings };
}

export function suggestedName(r: BenchResult, peer: string): string {
  const variant = r.transport || r.carrier || r.kind;
  return `${variant}-${peer.replace(/[^0-9a-fA-F.]/g, '-')}`.slice(0, 64);
}

// The managed relay that is the test's other server: the one whose panel is at its address.
export function relayOfPeer(
  relays: TunnelRelay[],
  report: Pick<TunnelBenchReport, 'peer' | 'peerAddr4' | 'peerAddr6'>,
): TunnelRelay | undefined {
  const addrs = [report.peer, report.peerAddr4, report.peerAddr6].filter(Boolean);
  return relays.find((relay) => {
    try {
      return addrs.includes(new URL(relay.url).hostname.replace(/^\[|\]$/g, ''));
    } catch {
      return false;
    }
  });
}

export interface PathClause {
  code: string;
  values: Record<string, string>;
}

// What the path does, as the clauses of one sentence, each with the figure that shows it.
export function pathClauses(findings: string[], path: BenchPath | null | undefined): PathClause[] {
  const hold = path?.hold;
  const values: Record<string, Record<string, string>> = {
    loss: { loss: path?.loss ? isolate(`${path.loss}%`) : '' },
    perFlow: { rate: path?.downMbps ? isolate(`${mbps(path.downMbps)} Mbps`) : '' },
    narrowMtu: { mtu: isolate(path?.mtu ?? 0) },
    cutsFlows: {
      seconds: isolate(Math.round(hold?.seconds ?? 0)),
      size: isolate(`${Math.round((hold?.bytes ?? 0) / 1e6)} MB`),
    },
    slowsFlows: { rate: isolate(`${mbps(hold?.endMbps ?? 0)} Mbps`) },
  };
  return findings.map((code) => {
    const shown = values[code] ?? {};
    // Without the bare path's own figure, the finding came from the tunnels and has none.
    return Object.values(shown).includes('')
      ? { code: `${code}Some`, values: {} }
      : { code, values: shown };
  });
}

// The tunnels a finished test found about as good as its best, by the short names their
// makers use; what was measured on this path says more than any rule about such paths.
export function bestSuited(results: BenchResult[]): string[] {
  const ranked = rankBenchResults(results, 'all').map((r) => r.result);
  const near = ranked.filter((r) => r.stage === 'full' && r.score >= ranked[0].score - 15);
  const names = near.map((r) => [r.transport || r.carrier || r.kind, ...tuningLabels(r)].join(' '));
  return [...new Set(names)].slice(0, 3);
}

// joinClauses lists clauses the way the reader's language does.
export function joinClauses(clauses: string[], language: string): string {
  try {
    return new Intl.ListFormat(language, { style: 'long', type: 'conjunction' }).format(clauses);
  } catch {
    return clauses.join(', ');
  }
}

// The address the other server reaches this panel at: the browser's own, unless the
// browser came through a tunnel to the loopback, which the other server cannot use.
export function defaultPanelUrl(location: Pick<Location, 'origin' | 'hostname'>, basePath = '/') {
  const host = location.hostname.replace(/^\[|\]$/g, '');
  if (host === 'localhost' || host === '::1' || /^127\./.test(host)) return '';
  const path = basePath.startsWith('/') ? basePath : `/${basePath}`;
  return location.origin + (path.endsWith('/') ? path : `${path}/`);
}

export function mbps(v: number): string {
  if (!v) return '-';
  return v >= 100 ? v.toFixed(0) : v.toFixed(1);
}

// isolate keeps a value such as "590.49 MB" or an address whole inside right-to-left text.
export function isolate(value: string | number): string {
  return `\u2068${value}\u2069`;
}
