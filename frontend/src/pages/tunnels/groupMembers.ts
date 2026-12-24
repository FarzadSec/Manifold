import type { GroupMemberStatus, PortForward, TunnelView } from '@/generated/types';

const KERNEL = ['gre', 'gretap', 'ip6gre', 'ip6gretap', 'ipip', 'sit'];

// groupCandidates are the tunnels that can carry a group's ports, as the server checks too: relay
// ends, or this panel's ends of relay relayId's tunnels, with a tunnel address or BackPack reverse.
export function groupCandidates(tunnels: TunnelView[], relayId: number): TunnelView[] {
  const withAddress = (t: TunnelView) =>
    KERNEL.includes(t.kind) || t.kind === 'l3' || t.kind === 'reverse';
  if (relayId > 0) {
    return tunnels.filter((t) => t.role === 'client' && t.relayId === relayId && withAddress(t));
  }
  return tunnels.filter((t) => t.role === 'server' && withAddress(t));
}

// activeMembers is where a group sends its ports as far as the tunnels' own states tell, for a list
// that has not asked the server running the group: members before backups, fully up before degraded.
export function activeMembers(
  mode: string,
  members: number[],
  backups: number[],
  tunnels: TunnelView[],
  draining: number[] = [],
): number[] {
  const inState = (ids: number[], state: string) =>
    ids.filter(
      (id) => !draining.includes(id) && tunnels.find((t) => t.id === id)?.status?.state === state,
    );
  const live = [
    inState(members, 'up'),
    inState(backups, 'up'),
    inState(members, 'degraded'),
    inState(backups, 'degraded'),
  ].find((ids) => ids.length > 0);
  const chosen = live ?? members;
  return mode === 'failover' ? chosen.slice(0, 1) : chosen;
}

// moveMember puts a member one place up (-1) or down (1), its weight with it.
export function moveMember<T>(list: T[], at: number, by: -1 | 1): T[] {
  const to = at + by;
  if (to < 0 || to >= list.length) return list;
  const out = [...list];
  [out[at], out[to]] = [out[to], out[at]];
  return out;
}

export interface MemberRate {
  up: number;
  down: number;
}

// ratesBetween turns two readings of the members' byte counters into bytes a second; a counter that
// went back belongs to rules made anew and has no rate yet.
export function ratesBetween(
  before: GroupMemberStatus[],
  now: GroupMemberStatus[],
  seconds: number,
): Record<number, MemberRate> {
  const out: Record<number, MemberRate> = {};
  if (seconds <= 0) return out;
  for (const m of now) {
    const was = before.find((b) => b.tunnelId === m.tunnelId)?.traffic;
    if (!was || m.traffic.upBytes < was.upBytes || m.traffic.downBytes < was.downBytes) continue;
    out[m.tunnelId] = {
      up: (m.traffic.upBytes - was.upBytes) / seconds,
      down: (m.traffic.downBytes - was.downBytes) / seconds,
    };
  }
  return out;
}

// unlikeMTUs is the smallest MTU of a group whose tunnels differ, which its UDP protocols must fit
// since a client can land on any of them; 0 when there is nothing to say.
export function unlikeMTUs(members: GroupMemberStatus[], forwards: PortForward[]): number {
  const mtus = members.map((m) => m.mtu).filter((n) => n > 0);
  const carriesUDP = forwards.some((f) => !f.off && f.proto !== 'tcp');
  if (!carriesUDP || mtus.length < 2 || new Set(mtus).size < 2) return 0;
  return Math.min(...mtus);
}

// L2TP/IPsec through a relay: IKE, NAT traversal and ESP; UDP 1701 rides inside IPsec.
export const L2TP_FORWARDS: PortForward[] = [
  { listen: '500', target: '', proto: 'udp' },
  { listen: '4500', target: '', proto: 'udp' },
  { listen: '', target: '', proto: 'esp' },
];
