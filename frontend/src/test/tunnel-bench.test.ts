import { describe, expect, it } from 'vitest';

import type { BenchPath, BenchResult, TunnelRelay } from '@/generated/types';
import {
  bestSuited,
  candidateFromKey,
  defaultPanelUrl,
  groupBenchFaults,
  joinClauses,
  pathClauses,
  rankBenchResults,
  relayOfPeer,
  resultToRequest,
} from '@/pages/tunnels/benchInfo';

const row = (key: string, over: Partial<BenchResult> = {}): BenchResult =>
  ({
    ...candidateFromKey(key),
    state: 'ok',
    score: 0,
    tcpScore: 0,
    udpScore: 0,
    ...over,
  }) as BenchResult;

const report = { role: 'client', peer: '198.51.100.7', peerAddr4: '198.51.100.7', peerAddr6: '' };

describe('a result in the tunnel form', () => {
  it('carries every setting it was measured with', () => {
    const tuned = row('reverse:tcpmux', { engine: 2, encryption: 'stealth', stripe: 8 });
    expect(resultToRequest(tuned, report, 'r')).toEqual({
      name: 'r',
      kind: 'reverse',
      role: 'client',
      enable: true,
      relayId: 0,
      settings: {
        forwards: [],
        nat: 'masquerade',
        remoteAddr: '198.51.100.7',
        transport: 'tcpmux',
        engine: 2,
        encryption: 'stealth',
        stripe: 8,
      },
    });
  });

  it('dials the address of the family its outer packets have, from either server', () => {
    const relay = { ...report, role: 'server', peerAddr6: '2001:db8::7' };
    const made = resultToRequest(row('ip6gre', { mtu: 1400 }), relay, 'six');
    expect(made.role).toBe('server');
    expect(made.settings).toMatchObject({ remoteAddr: '2001:db8::7', mtu: 1400 });
  });
});

describe('the managed relay offered for the other end', () => {
  const relay = (id: number, url: string) => ({ id, url, name: `r${id}` }) as TunnelRelay;
  it('is the one whose panel is at the other server of the test', () => {
    const relays = [
      relay(1, 'https://203.0.113.9:2053/x/'),
      relay(2, 'not a url'),
      relay(3, 'https://198.51.100.7:2053/x/'),
    ];
    expect(relayOfPeer(relays, report)?.id).toBe(3);
    expect(relayOfPeer(relays.slice(0, 2), report)).toBeUndefined();
  });
});

describe('the panel address a test link offers', () => {
  it('is the address the browser reached, with the base path', () => {
    expect(
      defaultPanelUrl({ origin: 'https://p.example.com:2053', hostname: 'p.example.com' }, '/x/'),
    ).toBe('https://p.example.com:2053/x/');
    expect(
      defaultPanelUrl({ origin: 'http://[2001:db8::1]:2053', hostname: '[2001:db8::1]' }, 'x'),
    ).toBe('http://[2001:db8::1]:2053/x/');
  });

  it('is left to the server when the browser came in through the loopback', () => {
    for (const hostname of ['localhost', '127.0.0.1', '127.0.1.1', '[::1]']) {
      expect(defaultPanelUrl({ origin: `http://${hostname}:2053`, hostname }, '/')).toBe('');
    }
  });
});

describe('the list of results', () => {
  const results = [
    row('gre', { score: 90, tcpScore: 95, udpScore: 70 }),
    row('gretap', { score: 90, tcpScore: 95, udpScore: 69 }),
    row('reverse:udp', { score: 32, tcpScore: 0, udpScore: 99 }),
    row('l3:xdi:client', { score: 80, tcpScore: 60, udpScore: 97 }),
    row('sit', { state: 'failed', score: 0 }),
  ];
  const listed = (view: 'all' | 'tcp' | 'udp') =>
    rankBenchResults(results, view).map(({ rank, result }) => `${rank} ${result.key}`);

  it('ranks best first for each kind of service, equals together', () => {
    expect(listed('all')).toEqual(['1 gre', '1 gretap', '3 l3:xdi:client', '4 reverse:udp']);
    expect(listed('udp')).toEqual(['1 reverse:udp', '2 l3:xdi:client', '3 gre', '4 gretap']);
    // A tunnel without TCP has no place among those for TCP services.
    expect(listed('tcp')).toEqual(['1 gre', '1 gretap', '3 l3:xdi:client']);
  });

  it('tells a shared cause once, apart by what a filter would see', () => {
    const groups = groupBenchFaults([
      row('gre', { state: 'skipped', reason: 'noKernel', where: 'server' }),
      row('ipip', { state: 'skipped', reason: 'noKernel', where: 'server' }),
      row('sit', { state: 'skipped', reason: 'noKernel', where: 'client' }),
      row('reverse:kcp', { state: 'failed', reason: 'noAnswer' }),
      row('reverse:quic', { state: 'failed', reason: 'noAnswer' }),
      row('l3:xdi:client', { state: 'failed', reason: 'noAnswer' }),
      row('reverse:tcp'),
    ]);
    expect(
      groups.map((g) => `${g.reason}@${g.where}/${g.outer}: ${g.results.map((r) => r.key)}`),
    ).toEqual([
      'noAnswer@/udp: reverse:kcp,reverse:quic',
      'noAnswer@/icmp: l3:xdi:client',
      'noKernel@server/: gre,ipip',
      'noKernel@client/: sit',
    ]);
  });
});

describe('what the path does, in words', () => {
  const path = { loss: 3.1, downMbps: 12.04, mtu: 1420, hold: { seconds: 9.6, bytes: 25e6 } };

  it('gives each finding its figure, and none when only the tunnels showed it', () => {
    const plain = (s: string) => s.replace(/[\u2068\u2069]/g, '');
    const shown = pathClauses(['loss', 'perFlow', 'cutsFlows'], path as BenchPath);
    expect(shown.map((c) => [c.code, ...Object.values(c.values).map(plain)])).toEqual([
      ['loss', '3.1%'],
      ['perFlow', '12.0 Mbps'],
      ['cutsFlows', '10', '25 MB'],
    ]);
    expect(pathClauses(['loss', 'udpBlocked'], null).map((c) => c.code)).toEqual([
      'lossSome',
      'udpBlocked',
    ]);
  });

  it('names what was measured best, not what a rule would expect', () => {
    const full = { stage: 'full', tcpScore: 1, udpScore: 1 };
    expect(
      bestSuited([
        row('reverse:tcp', { ...full, score: 93, stripe: 8 }),
        row('l3:awg:client', { ...full, score: 85 }),
        row('l3:awg:server', { ...full, score: 84 }),
        row('reverse:ws', { ...full, score: 83, stage: 'screen' }),
        row('reverse:kcp', { ...full, score: 60 }),
      ]),
    ).toEqual(['tcp stripe ×8', 'awg']);
  });

  it('joins them the way the language does', () => {
    expect(joinClauses(['a', 'b', 'c'], 'en-US')).toBe('a, b, and c');
    expect(joinClauses(['الف', 'ب'], 'fa-IR')).toBe('الف و ب');
  });
});
