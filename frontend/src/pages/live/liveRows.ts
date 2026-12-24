import type { LiveSpeeds, Speed } from '@/api/liveSpeeds';

export interface LiveInbound {
  id: number;
  name: string;
  protocol: string;
  port: number;
  /** 0 is this server. */
  nodeId: number;
  enabled: boolean;
}

export interface LiveRow extends LiveInbound {
  speed: Speed;
  /** Both directions over the last seconds; the list is ordered by it so that rows do not dance. */
  recent: number;
  /** Part of what all listed inbounds pass, 0 to 1. */
  share: number;
  trend: number[];
}

export interface LiveFilter {
  protocol: string;
  nodeId: number | null;
}

const RECENT_FRAMES = 10;
const STILL: Speed = { up: 0, down: 0 };

const both = (speed: Speed | undefined): number => (speed ? speed.up + speed.down : 0);

export function toLiveInbounds(rows: readonly unknown[]): LiveInbound[] {
  return (rows as Record<string, unknown>[]).map((row) => ({
    id: Number(row.id),
    name: String(row.remark || row.tag || `#${row.id}`),
    protocol: String(row.protocol),
    port: Number(row.port) || 0,
    nodeId: Number(row.nodeId) || 0,
    enabled: row.enable !== false,
  }));
}

export function filterInbounds(
  inbounds: readonly LiveInbound[],
  filter: LiveFilter,
): LiveInbound[] {
  return inbounds.filter(
    (row) =>
      (!filter.protocol || row.protocol === filter.protocol) &&
      (filter.nodeId === null || row.nodeId === filter.nodeId),
  );
}

export function liveRows(
  inbounds: readonly LiveInbound[],
  history: readonly LiveSpeeds[],
): LiveRow[] {
  const now = history.at(-1);
  const recentFrames = history.slice(-RECENT_FRAMES);
  const all = inbounds.reduce((sum, row) => sum + both(now?.inbounds.get(row.id)), 0);
  return inbounds
    .map((row) => {
      const speed = now?.inbounds.get(row.id) ?? STILL;
      const recent = recentFrames.reduce((sum, frame) => sum + both(frame.inbounds.get(row.id)), 0);
      return {
        ...row,
        speed,
        recent: recentFrames.length ? recent / recentFrames.length : 0,
        share: all > 0 ? both(speed) / all : 0,
        trend: history.map((frame) => both(frame.inbounds.get(row.id))),
      };
    })
    .sort(
      (a, b) =>
        b.recent - a.recent ||
        Number(b.enabled) - Number(a.enabled) ||
        a.name.localeCompare(b.name, undefined, { numeric: true }),
    );
}

/** What the listed inbounds pass together, for every frame of the history. */
export function totalsOf(
  inbounds: readonly LiveInbound[],
  history: readonly LiveSpeeds[],
): Speed[] {
  return history.map((frame) =>
    inbounds.reduce<Speed>((sum, row) => {
      const speed = frame.inbounds.get(row.id);
      return speed ? { up: sum.up + speed.up, down: sum.down + speed.down } : sum;
    }, STILL),
  );
}

const ENGINES = new Set(['wireguard', 'openvpn', 'l2tp', 'browser', 'tuic', 'mtproto']);

/** Which engine counts the users of a protocol; Xray counts a user over all of its inbounds. */
export function engineOf(protocol: string): string {
  if (!protocol) return '';
  return ENGINES.has(protocol) ? protocol : 'xray';
}
