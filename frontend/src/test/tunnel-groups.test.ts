import { describe, expect, it } from 'vitest';

import type { GroupMemberStatus, TunnelView } from '@/generated/types';
import {
  L2TP_FORWARDS,
  activeMembers,
  groupCandidates,
  moveMember,
  ratesBetween,
  unlikeMTUs,
} from '@/pages/tunnels/groupMembers';
import { addPorts } from '@/pages/tunnels/portList';

const tunnel = (id: number, kind: string, role: string, state?: string) =>
  ({
    id,
    kind,
    role,
    name: `t${id}`,
    settings: {},
    status: state ? { state } : undefined,
  }) as TunnelView;

const tunnels = [
  tunnel(1, 'gre', 'server', 'down'),
  tunnel(2, 'ipip', 'server', 'up'),
  tunnel(3, 'l3', 'server', 'degraded'),
  tunnel(4, 'reverse', 'server', 'up'),
  tunnel(5, 'gre', 'client', 'up'),
];

describe('tunnel groups', () => {
  it('offers relay ends with a tunnel address and BackPack reverse relay ends', () => {
    expect(groupCandidates(tunnels, 0).map((t) => t.id)).toEqual([1, 2, 3, 4]);
  });

  it("offers, for a relay, this panel's ends of that relay's tunnels, reverse ones included", () => {
    const relayed = [
      { ...tunnel(6, 'gre', 'client', 'up'), relayId: 2 },
      { ...tunnel(7, 'l3', 'client', 'up'), relayId: 2 },
      { ...tunnel(8, 'reverse', 'client', 'up'), relayId: 2 },
      { ...tunnel(9, 'gre', 'client', 'up'), relayId: 3 },
      { ...tunnel(10, 'gre', 'server', 'up'), relayId: 2 },
    ] as TunnelView[];
    expect(groupCandidates([...tunnels, ...relayed], 2).map((t) => t.id)).toEqual([6, 7, 8]);
  });

  it('marks where the relay sends the ports now', () => {
    expect(activeMembers('failover', [1, 2, 3], [], tunnels)).toEqual([2]);
    expect(activeMembers('balance', [1, 2, 3], [], tunnels)).toEqual([2]);
    expect(activeMembers('balance', [1, 3], [], tunnels)).toEqual([3]);
    expect(activeMembers('balance', [1], [], tunnels)).toEqual([1]);
    expect(activeMembers('balance', [2, 3], [], tunnels, [2])).toEqual([3]);
  });

  // As the relay decides it: a backup fully up before a degraded member, every member if none answers.
  it('turns to the backups only when no member answers', () => {
    expect(activeMembers('balance', [2], [3], tunnels)).toEqual([2]);
    expect(activeMembers('balance', [1], [2, 3], tunnels)).toEqual([2]);
    expect(activeMembers('balance', [3], [2], tunnels)).toEqual([2]);
    expect(activeMembers('failover', [1], [2, 3], tunnels)).toEqual([2]);
    expect(
      activeMembers(
        'balance',
        [1],
        [4],
        [tunnel(1, 'gre', 'server', 'down'), tunnel(4, 'gre', 'server', 'down')],
      ),
    ).toEqual([1]);
  });
});

const member = (tunnelId: number, up: number, down: number, mtu = 0) =>
  ({
    tunnelId,
    mtu,
    traffic: { connections: 0, upBytes: up, downBytes: down },
  }) as GroupMemberStatus;

describe('how a group runs', () => {
  it('reads rates from two counts and skips one whose counters began again', () => {
    const before = [member(1, 1000, 5000), member(2, 9000, 9000)];
    const now = [member(1, 6000, 25000), member(2, 10, 10), member(3, 5, 5)];
    expect(ratesBetween(before, now, 5)).toEqual({ 1: { up: 1000, down: 4000 } });
  });

  it('names the smallest MTU only where UDP can meet tunnels of different ones', () => {
    const mixed = [member(1, 0, 0, 1476), member(2, 0, 0, 1380), member(3, 0, 0, 0)];
    expect(unlikeMTUs(mixed, [{ listen: '51820', proto: 'udp' }])).toBe(1380);
    expect(unlikeMTUs(mixed, [{ listen: '443', proto: 'tcp' }])).toBe(0);
    expect(unlikeMTUs(mixed, [{ listen: '53', proto: 'udp', off: true }])).toBe(0);
    expect(unlikeMTUs([mixed[0], mixed[2]], [{ listen: '53', proto: 'both' }])).toBe(0);
  });

  it('moves a member within the list and no further', () => {
    expect(moveMember([5, 6, 7], 2, -1)).toEqual([5, 7, 6]);
    expect(moveMember([5, 6, 7], 0, -1)).toEqual([5, 6, 7]);
  });

  // ESP names no port, and the L2TP preset is nothing without it.
  it('adds IKE, NAT traversal and ESP to the ports typed already', () => {
    expect(addPorts('500/udp, 443', L2TP_FORWARDS, 'gre')).toBe('500/udp, 443, 4500/udp, esp');
  });
});
