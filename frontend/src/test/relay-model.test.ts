import { describe, expect, it } from 'vitest';

import type {
  TunnelGroupView,
  TunnelHistorySample,
  TunnelStatus,
  TunnelView,
} from '@/generated/types';
import {
  buildTopology,
  combinedQuality,
  deriveHistory,
  groupHealth,
  holdGaps,
  hostOf,
  portMap,
  probeHistory,
  failingPaths,
  healthOf,
  pathSummary,
} from '@/pages/relay/relayModel';

function end(over: Partial<TunnelView>): TunnelView {
  return {
    id: 1,
    pairId: 'p',
    name: 'origin-a',
    kind: 'gre',
    role: 'server',
    enable: true,
    relayId: 0,
    settings: { remoteAddr: '198.51.100.7', localIp: '10.80.0.1/30', peerIp: '10.80.0.2' },
    createdAt: 0,
    updatedAt: 0,
    status: {
      id: over.id ?? 1,
      state: 'up',
      latencyMs: 20,
      loss: 0,
      rxBytes: 0,
      txBytes: 0,
      since: 0,
    },
    ...over,
  };
}

function group(over: Partial<TunnelGroupView>): TunnelGroupView {
  return {
    id: 1,
    name: 'balance',
    mode: 'balance',
    members: [],
    backups: [],
    weights: [],
    draining: [],
    enable: true,
    forwards: [],
    pairId: '',
    relayId: 0,
    sticky: false,
    createdAt: 0,
    ...over,
  };
}

function st(id: number, rx: number, tx: number, over: Partial<TunnelStatus> = {}): TunnelStatus {
  return { id, state: 'up', latencyMs: 30, loss: 0, rxBytes: rx, txBytes: tx, since: 0, ...over };
}

describe('relay port map', () => {
  it('lists where each public port goes: forwards, BackPack carrier ports and group ports', () => {
    const tunnels = [
      end({
        id: 1,
        settings: {
          remoteAddr: '198.51.100.7',
          peerIp: '10.80.0.2',
          forwards: [
            { listen: '443', target: '', proto: 'tcp' },
            { listen: '2000-2010', target: '3000-3010', proto: 'both' },
            { listen: '', target: '', proto: 'esp' },
          ],
        },
      }),
      end({
        id: 2,
        name: 'wss-origin',
        kind: 'reverse',
        settings: { transport: 'kcp', port: 8443, forwards: [{ listen: '80', proto: 'tcp' }] },
      }),
      // A client end listens on its reverse forwards, not on the server's forwards.
      end({
        id: 3,
        name: 'client-end',
        role: 'client',
        settings: {
          peerIp: '10.81.0.1',
          forwards: [{ listen: '9999', proto: 'tcp' }],
          reverseForwards: [{ listen: '25', target: '2525', proto: 'tcp' }],
        },
      }),
    ];
    const groups = [
      group({ id: 4, name: 'web', members: [1, 2], forwards: [{ listen: '8080', proto: 'tcp' }] }),
      group({ id: 5, name: 'placed', relayId: 3, forwards: [{ listen: '7000', proto: 'tcp' }] }),
    ];
    const rows = portMap(tunnels, groups).map((r) => [
      r.listen,
      r.proto,
      r.source,
      r.name,
      r.target,
    ]);
    expect(rows).toEqual([
      ['25', 'tcp', 'forward', 'client-end', '10.81.0.1:2525'],
      ['80', 'tcp', 'forward', 'wss-origin', ':80'],
      ['443', 'tcp', 'forward', 'origin-a', '10.80.0.2:443'],
      ['2000-2010', 'both', 'forward', 'origin-a', '10.80.0.2:3000-3010'],
      ['8080', 'tcp', 'group', 'web', 'origin-a, wss-origin'],
      ['8443', 'udp', 'carrier', 'wss-origin', 'KCP'],
      ['', 'esp', 'forward', 'origin-a', '10.80.0.2'],
    ]);
  });

  it('gives a layer-3 end a carrier port only on the side that listens', () => {
    const listening = end({
      id: 1,
      kind: 'l3',
      settings: { carrier: 'sni', dialer: 'client', port: 443 },
    });
    const dialling = end({
      id: 2,
      kind: 'l3',
      settings: { carrier: 'udp', dialer: 'server', port: 5000 },
    });
    expect(portMap([listening, dialling], []).map((r) => [r.tunnelId, r.listen, r.proto])).toEqual([
      [1, '443', 'tcp'],
    ]);
  });

  it('marks a group port down when no member answers and disabled when the group is off', () => {
    const tunnels = [
      end({ id: 1, status: st(1, 0, 0, { state: 'down' }) }),
      end({ id: 2, status: st(2, 0, 0, { state: 'degraded' }) }),
    ];
    expect(groupHealth(group({ members: [1] }), tunnels)).toBe('down');
    expect(groupHealth(group({ members: [1, 2] }), tunnels)).toBe('degraded');
    expect(groupHealth(group({ members: [1], backups: [2] }), tunnels)).toBe('degraded');
    expect(groupHealth(group({ members: [2], enable: false }), tunnels)).toBe('disabled');
  });
});

describe('relay history', () => {
  it('turns byte counters into rates per interval and sums them per moment', () => {
    const samples: TunnelHistorySample[] = [
      { t: 0, statuses: [st(1, 0, 0), st(2, 1000, 0)] },
      { t: 3000, statuses: [st(1, 3000, 300), st(2, 4000, 600)] },
      { t: 6000, statuses: [st(1, 9000, 300), st(2, 4000, 600)] },
    ];
    const h = deriveHistory(samples);
    expect(h.times).toEqual([3000, 6000]);
    expect(h.tunnels.get(1)?.rx).toEqual([1000, 2000]);
    expect(h.tunnels.get(1)?.tx).toEqual([100, 0]);
    expect(h.total.rx).toEqual([2000, 2000]);
    expect(h.total.tx).toEqual([300, 0]);
  });

  it('gives a coarse interval its mean rate, not the rate of its last seconds', () => {
    const h = deriveHistory([
      { t: 0, statuses: [st(1, 0, 0)] },
      { t: 30_000, statuses: [st(1, 30_000 * 50, 0)] },
    ]);
    expect(h.tunnels.get(1)?.rx).toEqual([50_000]);
  });

  it('leaves a gap where a counter restarted or a tunnel was missing, instead of a spike', () => {
    const h = deriveHistory([
      { t: 0, statuses: [st(1, 5_000_000, 0)] },
      { t: 3000, statuses: [st(1, 100, 0)] },
      { t: 6000, statuses: [] },
      { t: 9000, statuses: [st(1, 400, 0)] },
      { t: 12000, statuses: [st(1, 700, 0)] },
    ]);
    expect(h.tunnels.get(1)?.rx).toEqual([null, null, null, 100]);
    expect(h.total.rx).toEqual([0, 0, 0, 100]);
  });

  it('keeps latency only while the tunnel answers, and loss while it is measured', () => {
    const h = deriveHistory([
      { t: 0, statuses: [st(1, 0, 0)] },
      { t: 3000, statuses: [st(1, 0, 0, { latencyMs: 41, loss: 3 })] },
      { t: 6000, statuses: [st(1, 0, 0, { state: 'down', latencyMs: 41, loss: 100 })] },
      { t: 9000, statuses: [st(1, 0, 0, { state: 'connecting', latencyMs: 0, loss: 0 })] },
    ]);
    expect(h.tunnels.get(1)?.latency).toEqual([41, null, null]);
    expect(h.tunnels.get(1)?.loss).toEqual([3, 100, null]);
  });
});

describe('relay topology', () => {
  it('draws one node per other server, from the dialled address or the one that dialled in', () => {
    const tunnels = [
      end({ id: 1, settings: { remoteAddr: '198.51.100.7' } }),
      end({ id: 2, kind: 'ipip', settings: { remoteAddr: '198.51.100.7' } }),
      end({
        id: 3,
        kind: 'reverse',
        settings: { port: 8443 },
        status: st(3, 0, 0, { peer: '[2001:db8::9]:52011' }),
      }),
      end({
        id: 4,
        kind: 'reverse',
        settings: { port: 8444 },
        status: st(4, 0, 0, { state: 'connecting' }),
      }),
    ];
    const { peers } = buildTopology(tunnels, []);
    expect(peers.map((p) => [p.host, p.tunnels.map((t) => t.id)])).toEqual([
      ['198.51.100.7', [1, 2]],
      ['2001:db8::9', [3]],
      ['', [4]],
    ]);
  });

  it('takes the worst state of a server tunnels for its node', () => {
    const { peers } = buildTopology(
      [end({ id: 1 }), end({ id: 2, status: st(2, 0, 0, { state: 'error' }) })],
      [],
    );
    expect(peers[0].health).toBe('down');
  });

  it('puts the servers of a group next to each other, ahead of the rest', () => {
    const tunnels = [
      end({ id: 1, settings: { remoteAddr: '192.0.2.1' } }),
      end({ id: 2, settings: { remoteAddr: '192.0.2.2' } }),
      end({ id: 3, settings: { remoteAddr: '192.0.2.3' }, status: st(3, 0, 0, { state: 'down' }) }),
    ];
    const { peers, clusters } = buildTopology(tunnels, [
      group({ id: 9, mode: 'failover', members: [3], backups: [1] }),
    ]);
    expect(peers.map((p) => p.host)).toEqual(['192.0.2.3', '192.0.2.1', '192.0.2.2']);
    expect(clusters[0].peerKeys).toEqual(['host:192.0.2.3', 'host:192.0.2.1']);
    // The member is down, so failover sends the ports to the backup.
    expect(clusters[0].active).toEqual([1]);
  });
});

describe('relay topology with reverse members', () => {
  it('clusters reverse ends by the address that dialled in, and one still waiting on its own', () => {
    const reverse = (id: number, peer?: string, state = 'up') =>
      end({
        id,
        kind: 'reverse',
        settings: { transport: 'wssmux', port: 8440 + id },
        status: st(id, 0, 0, { state, peer }),
      });
    const tunnels = [
      reverse(1, '203.0.113.5:40001'),
      reverse(2, '203.0.113.5:40002'),
      reverse(3, undefined, 'connecting'),
      end({ id: 4, settings: { remoteAddr: '192.0.2.9' } }),
    ];
    const { peers, clusters } = buildTopology(tunnels, [
      group({ id: 1, members: [1, 3], backups: [2] }),
    ]);
    expect(peers.map((p) => p.key)).toEqual(['host:203.0.113.5', 'tunnel:3', 'host:192.0.2.9']);
    expect(clusters[0].peerKeys).toEqual(['host:203.0.113.5', 'tunnel:3']);
    expect(clusters[0].active).toEqual([1]);
  });
});

describe('relay helpers', () => {
  it('reads a host out of host:port and [v6]:port, and keeps a bare v6 address', () => {
    expect(hostOf('198.51.100.7:52011')).toBe('198.51.100.7');
    expect(hostOf('[2001:db8::1]:443')).toBe('2001:db8::1');
    expect(hostOf('2001:db8::1')).toBe('2001:db8::1');
  });

  it('shows an up end that lost a protocol as degraded, and names each path', () => {
    const paths = (udp: string, tcp: string) => [
      { proto: 'udp', state: udp, latencyMs: 42, loss: 0, samples: [] },
      { proto: 'tcp', state: tcp, latencyMs: 0, loss: 100, samples: [] },
    ];
    const partial = end({ status: st(1, 0, 0, { paths: paths('up', 'down') }) });
    expect(healthOf(partial)).toBe('degraded');
    expect(failingPaths(partial.status).map((p) => p.proto)).toEqual(['tcp']);
    expect(pathSummary(partial.status, (s) => s)).toBe('UDP 42 ms · TCP down');
    // Nothing answers: the end's own state already says down, no path is singled out.
    const dead = end({ status: st(1, 0, 0, { state: 'down', paths: paths('down', 'down') }) });
    expect(healthOf(dead)).toBe('down');
    expect(failingPaths(dead.status)).toEqual([]);
    expect(healthOf(end({ status: st(1, 0, 0, { paths: paths('up', 'up') }) }))).toBe('up');
  });
});

describe('relay quality lines', () => {
  it('averages latency and takes the worst loss over the ends that answer, holding gaps', () => {
    const h = deriveHistory([
      { t: 0, statuses: [st(1, 0, 0), st(2, 0, 0)] },
      {
        t: 3000,
        statuses: [
          st(1, 0, 0, { latencyMs: 20, loss: 1 }),
          st(2, 0, 0, { latencyMs: 40, loss: 5 }),
        ],
      },
      {
        t: 6000,
        statuses: [
          st(1, 0, 0, { state: 'down', loss: 100 }),
          st(2, 0, 0, { latencyMs: 60, loss: 0 }),
        ],
      },
      {
        t: 9000,
        statuses: [st(1, 0, 0, { state: 'disabled' }), st(2, 0, 0, { state: 'connecting' })],
      },
    ]);
    const q = combinedQuality(h);
    expect(q.latency).toEqual([30, 60, null]);
    expect(q.loss).toEqual([5, 0, null]);
    expect(holdGaps([null, 30, null, 60])).toEqual([0, 30, 30, 60]);
  });

  it('lines up each protocol round trip with the rate intervals, empty while it does not answer', () => {
    const probed = (id: number, udp: number, tcp?: string) =>
      st(id, 0, 0, {
        paths: [
          { proto: 'udp', state: 'up', latencyMs: udp, loss: 0, samples: [] },
          ...(tcp ? [{ proto: 'tcp', state: tcp, latencyMs: 30, loss: 0, samples: [] }] : []),
        ],
      });
    const series = probeHistory(
      [
        { t: 0, statuses: [probed(1, 9)] },
        { t: 3000, statuses: [probed(1, 10)] },
        { t: 6000, statuses: [st(1, 0, 0)] },
        { t: 9000, statuses: [probed(1, 12, 'down'), probed(2, 1, 'up')] },
        { t: 12000, statuses: [probed(1, 13, 'up')] },
      ],
      1,
    );
    expect(series).toEqual({ udp: [10, null, 12, 13], tcp: [null, null, null, 30] });
  });
});
