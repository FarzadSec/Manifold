import { describe, expect, it } from 'vitest';

import { protocolMix } from '@/pages/index/protocolMix';

const stats = (...emails: (string | [string, boolean])[]) =>
  emails.map((e) =>
    Array.isArray(e) ? { email: e[0], enable: e[1] } : { email: e, enable: true },
  );

describe('protocol mix on the overview', () => {
  it('counts each running service once and each active user once per protocol', () => {
    const mix = protocolMix([
      { id: 1, protocol: 'vless', enable: true, clientStats: stats('a', 'b', ['off', false]) },
      { id: 2, protocol: 'vless', enable: true, clientStats: stats('b', 'c') },
      { id: 3, protocol: 'vless', enable: false, clientStats: stats('d') },
      { id: 4, protocol: 'trojan', enable: true, clientStats: stats('a') },
    ]);
    expect(mix.rows).toEqual([
      { protocol: 'vless', services: 2, users: 3, folded: [] },
      { protocol: 'trojan', services: 1, users: 1, folded: [] },
    ]);
    expect(mix.totalServices).toBe(3);
  });

  it('folds protocols without a colour of their own into one row, after the rest', () => {
    const mix = protocolMix([
      { id: 1, protocol: 'tuic', enable: true, clientStats: stats('a', 'b', 'c', 'd') },
      { id: 2, protocol: 'l2tp', enable: true, clientStats: stats('e') },
      { id: 3, protocol: 'vmess', enable: true, clientStats: stats('f') },
    ]);
    expect(mix.rows).toEqual([
      { protocol: 'vmess', services: 1, users: 1, folded: [] },
      { protocol: 'other', services: 2, users: 5, folded: ['tuic', 'l2tp'] },
    ]);
  });

  it('orders by users, then by services, so the bar starts with the busiest protocol', () => {
    const mix = protocolMix([
      { id: 1, protocol: 'vmess', enable: true, clientStats: stats('a') },
      { id: 2, protocol: 'shadowsocks', enable: true, clientStats: [] },
      { id: 3, protocol: 'shadowsocks', enable: true, clientStats: [] },
      { id: 4, protocol: 'vless', enable: true, clientStats: stats('b', 'c') },
    ]);
    expect(mix.rows.map((r) => r.protocol)).toEqual(['vless', 'vmess', 'shadowsocks']);
  });

  it('ignores records the slim list returns without a protocol or stats', () => {
    const mix = protocolMix([{ id: 1, protocol: 'vless' }, { id: 2 }, null]);
    expect(mix.rows).toEqual([{ protocol: 'vless', services: 1, users: 0, folded: [] }]);
  });
});
