import { readFileSync } from 'node:fs';
import { join, resolve } from 'node:path';

import { describe, expect, it } from 'vitest';

import type { PortForward } from '@/generated/types';
import {
  addPorts,
  formatPortList,
  forwardText,
  notesOf,
  parsePortList,
  portCount,
  withNotes,
} from '@/pages/tunnels/portList';

interface PortListCase {
  name: string;
  kind?: string;
  transport?: string;
  engine?: number;
  carrier?: string;
  peerIp?: string;
  text: string;
  forwards?: PortForward[];
  canonical?: string;
  error?: string;
  errorKey?: string;
  errorParams?: Record<string, string>;
}

const repoRoot = resolve(process.cwd(), '..');
const cases: PortListCase[] = JSON.parse(
  readFileSync(join(repoRoot, 'internal', 'tunnel', 'testdata', 'port-lists.json'), 'utf8'),
);
const enUS = JSON.parse(
  readFileSync(join(repoRoot, 'internal', 'web', 'translation', 'en-US.json'), 'utf8'),
);

// The form shows the en-US message the Go parser would return, without its "tunnel: " prefix.
function english(key: string, params: Record<string, string>): string {
  const text: string = enUS.pages.tunnels.portErrors[key];
  return text.replace(/\{(\w+)\}/g, (_, name: string) => params[name] ?? `{${name}}`);
}

// Go fills target only when it differs; the fixture writes rows as Go marshals them.
const asGo = (rows: PortForward[]) =>
  rows.map(({ listen, ...f }) => (f.proto === 'esp' ? f : { listen, ...f }));

describe('the port list the tunnel form reads, held to the Go parser', () => {
  for (const tc of cases) {
    it(tc.name, () => {
      const got = parsePortList(tc.text, tc.kind ?? '', tc.transport ?? '', {
        engine: tc.engine,
        carrier: tc.carrier,
        peerIp: tc.peerIp,
      });
      if (tc.error) {
        expect(got).toEqual({
          error: { key: tc.errorKey, params: tc.errorParams },
        });
        expect(`tunnel: ${english(tc.errorKey!, tc.errorParams!)}`).toBe(tc.error);
        return;
      }
      if (!('forwards' in got)) throw new Error(`refused: ${JSON.stringify(got)}`);
      expect(asGo(got.forwards)).toEqual(tc.forwards);
      expect(formatPortList(got.forwards)).toBe(tc.canonical);
    });
  }
});

describe('adding preset ports to a list', () => {
  it('keeps what is typed and adds only ports it lacks, fitted to BackPack', () => {
    const l2tp: PortForward[] = [
      { listen: '500', proto: 'udp' },
      { listen: '4500', proto: 'udp' },
      { listen: '', proto: 'esp' },
    ];
    expect(addPorts('443, 500/both,', l2tp, 'reverse')).toBe('443, 500/both, 4500/both');
    expect(addPorts('', l2tp, 'gre')).toBe('500/udp, 4500/udp, esp');
    expect(addPorts('443', [{ listen: '443', proto: 'tcp' }], 'l3')).toBe('443');
  });

  it('keeps UDP alone where BackPack v2 can carry it', () => {
    const wg: PortForward[] = [{ listen: '51820', proto: 'udp' }];
    expect(addPorts('', wg, 'reverse', 'tcpmux')).toBe('51820/both');
    expect(addPorts('', wg, 'reverse', 'tcpmux', { engine: 2 })).toBe('51820/udp');
  });

  // A list edited as text lost every note, since the text has none.
  it('gives each forward its note back when the list is edited', () => {
    const stored: PortForward[] = [
      { listen: '443', proto: 'tcp', note: 'web' },
      { listen: '53', proto: 'udp', note: 'dns' },
    ];
    const edited = parsePortList('!443:2096, 8443, 53', 'gre');
    if (!('forwards' in edited)) throw new Error('refused');
    expect(withNotes(edited.forwards, notesOf(stored))).toEqual([
      { listen: '443', target: '2096', proto: 'tcp', off: true, note: 'web' },
      { listen: '8443', proto: 'tcp' },
      { listen: '53', proto: 'tcp' },
    ]);
  });

  it('writes a forward to another machine as a person reads it', () => {
    expect(forwardText({ listen: '443', host: '10.0.0.5', target: '80', proto: 'both' })).toBe(
      '443 → 10.0.0.5:80 TCP+UDP',
    );
    expect(forwardText({ listen: '443', host: 'fd00::5', proto: 'tcp' })).toBe(
      '443 → [fd00::5]:443 TCP',
    );
  });

  it('counts the ports a list listens on', () => {
    const got = parsePortList('443, 2053-2096/both, !9000-9100, esp', 'gre');
    if (!('forwards' in got)) throw new Error('refused');
    expect(portCount(got.forwards)).toBe(45);
  });
});
