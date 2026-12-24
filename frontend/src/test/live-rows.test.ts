import { describe, expect, it } from 'vitest';

import type { LiveSpeeds, Speed } from '@/api/liveSpeeds';
import {
  engineOf,
  filterInbounds,
  liveRows,
  toLiveInbounds,
  totalsOf,
} from '@/pages/live/liveRows';

const frame = (inbounds: Record<number, Speed>): LiveSpeeds => ({
  known: true,
  at: 1,
  total: { up: 0, down: 0 },
  inbounds: new Map(Object.entries(inbounds).map(([id, speed]) => [Number(id), speed])),
  users: new Map(),
  top: [],
});

const inbounds = toLiveInbounds([
  { id: 1, remark: 'Germany', tag: 'in-443', protocol: 'vless', port: 443 },
  { id: 2, remark: '', tag: 'n7-wg', protocol: 'wireguard', port: 51820, nodeId: 7 },
  { id: 3, remark: 'Off', tag: 'x', protocol: 'openvpn', port: 1194, enable: false },
  { id: 4, remark: 'Quiet', tag: 'y', protocol: 'openvpn', port: 1195 },
]);

describe('live inbound rows', () => {
  it('lists every inbound, the idle ones too, and splits the traffic between the moving ones', () => {
    const rows = liveRows(inbounds, [
      frame({ 1: { up: 100, down: 200 }, 2: { up: 0, down: 100 } }),
    ]);
    expect(rows.map((row) => [row.name, row.share])).toEqual([
      ['Germany', 0.75],
      ['n7-wg', 0.25],
      ['Quiet', 0],
      ['Off', 0],
    ]);
  });

  it('keeps the order while one frame is quiet, so rows do not jump about', () => {
    const history = [
      frame({ 1: { up: 0, down: 900 }, 2: { up: 0, down: 100 } }),
      frame({ 1: { up: 0, down: 900 }, 2: { up: 0, down: 100 } }),
      frame({ 2: { up: 0, down: 100 } }),
    ];
    const rows = liveRows(inbounds, history);
    expect(rows[0].name).toBe('Germany');
    expect(rows[0].speed).toEqual({ up: 0, down: 0 });
    expect(rows[0].trend).toEqual([900, 900, 0]);
  });

  it('adds up what the filter leaves', () => {
    const history = [frame({ 1: { up: 5, down: 50 }, 2: { up: 1, down: 10 } })];
    const onNode = filterInbounds(inbounds, { protocol: '', nodeId: 7 });
    expect(onNode.map((row) => row.id)).toEqual([2]);
    expect(totalsOf(onNode, history)).toEqual([{ up: 1, down: 10 }]);
    const here = filterInbounds(inbounds, { protocol: 'vless', nodeId: 0 });
    expect(totalsOf(here, history)).toEqual([{ up: 5, down: 50 }]);
  });

  it('asks Xray for the users of every protocol it serves', () => {
    expect(['', 'vless', 'hysteria', 'openvpn'].map(engineOf)).toEqual([
      '',
      'xray',
      'xray',
      'openvpn',
    ]);
  });
});
