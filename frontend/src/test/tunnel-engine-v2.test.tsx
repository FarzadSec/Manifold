import { readFileSync } from 'node:fs';
import { join, resolve } from 'node:path';

import { describe, expect, it, vi } from 'vitest';
import { fireEvent, screen, waitFor } from '@testing-library/react';

import TunnelFormModal from '@/pages/tunnels/TunnelFormModal';
import TunnelUpgradeModal from '@/pages/tunnels/TunnelUpgradeModal';
import { PROTOCOLS } from '@/pages/tunnels/protocols';
import { addPorts } from '@/pages/tunnels/portList';
import { endpointOf, tunnelLabel } from '@/pages/tunnels/tunnelInfo';
import { portMap } from '@/pages/relay/relayModel';
import type { TunnelView } from '@/generated/types';
import { HttpUtil, Msg } from '@/utils';
import {
  chooseSelectOption,
  fieldLabels,
  listSelectOptions,
  renderWithProviders,
} from './test-utils';

const row = (over: Partial<TunnelView>): TunnelView => ({
  id: 7,
  pairId: 'abcdef0123456789abcdef01',
  name: 'uk',
  kind: 'reverse',
  role: 'client',
  enable: true,
  relayId: 0,
  settings: {
    engine: 2,
    transport: 'tcpmux',
    dialer: 'client',
    port: 8443,
    remoteAddr: 'r.example',
  },
  createdAt: 0,
  updatedAt: 0,
  ...over,
});

const saved = () =>
  vi
    .mocked(HttpUtil.post)
    .mock.calls.filter(([url]) => /\/(add|update\/\d+)$/.test(String(url)))
    .at(-1)![1];

function answer(gets: Record<string, unknown> = {}) {
  vi.mocked(HttpUtil.get).mockImplementation(
    async (url: string) => new Msg(true, '', gets[url] ?? {}),
  );
  vi.mocked(HttpUtil.post).mockResolvedValue(new Msg(true, '', {}));
}

// The list draws only the options in view, so a protocol is found by typing its name, as an admin would.
function chooseProtocol(name: string) {
  const field = screen.getByLabelText('Protocol');
  fireEvent.mouseDown(field);
  fireEvent.change(field, { target: { value: name } });
  chooseSelectOption(field.id, name);
}

const suggestion = {
  '/panel/api/tunnels/suggest': {
    address: '203.0.113.10',
    localIp: '10.80.0.2/30',
    peerIp: '10.80.0.1',
    port: 20443,
    token: 'a'.repeat(48),
  },
};

function openForm(tunnel: TunnelView | null = null) {
  const onClose = vi.fn();
  renderWithProviders(<TunnelFormModal open relays={[]} tunnel={tunnel} onClose={onClose} />);
  return onClose;
}

describe("the form's protocols", () => {
  // The form offered an option the engine refused, or lacked a protocol, whenever one table changed alone.
  it('are the ones the engine has, with the options it takes', () => {
    const engine = JSON.parse(
      readFileSync(
        join(resolve(process.cwd(), '..'), 'internal/tunnel/testdata/protocols-v2.json'),
        'utf8',
      ),
    ) as { id: string }[];
    const mine = PROTOCOLS.filter((p) => p.id.includes(':')).map(
      ({ family: _family, label: _label, ...p }) => JSON.parse(JSON.stringify(p)) as { id: string },
    );
    const byId = (a: { id: string }, b: { id: string }) => a.id.localeCompare(b.id);
    expect(mine.sort(byId)).toEqual(engine.sort(byId));
  });

  it('start a new tunnel on BackPack 2 with an address and ports as all there is to give', async () => {
    answer(suggestion);
    const onClose = openForm();
    fireEvent.change(await screen.findByLabelText('Name'), { target: { value: 'uk' } });
    fireEvent.change(screen.getByLabelText("Other server's address"), {
      target: { value: 'r.example' },
    });
    fireEvent.change(screen.getByLabelText('Relay port'), { target: { value: '443, 51820/udp' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(onClose).toHaveBeenCalledWith(true));
    expect(saved()).toMatchObject({
      kind: 'reverse',
      settings: {
        engine: 2,
        transport: 'tcpmux',
        dialer: 'client',
        port: 20443,
        remoteAddr: 'r.example',
        forwards: [
          { listen: '443', proto: 'tcp' },
          { listen: '51820', proto: 'udp' },
        ],
      },
    });
  });

  it('leave nothing of the last protocol on the next one', async () => {
    answer(suggestion);
    const onClose = openForm(
      row({
        settings: {
          engine: 2,
          transport: 'tcpmux',
          dialer: 'client',
          port: 8443,
          remoteAddr: '198.51.100.7',
          localIp: '10.80.0.2/30',
          peerIp: '10.80.0.1',
          encryption: 'scrap',
          splash: true,
          stripe: 8,
          proxyProtocol: true,
        },
      }),
    );
    await screen.findByLabelText('Protocol');
    chooseProtocol('AmneziaWG');
    await waitFor(() => expect(fieldLabels()).toContain('Side that connects'));
    expect(fieldLabels()).not.toContain('Extra encryption');
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(onClose).toHaveBeenCalledWith(true));
    expect(saved()).toMatchObject({
      kind: 'l3',
      settings: {
        engine: 2,
        transport: '',
        carrier: 'awg',
        dialer: 'client',
        encryption: '',
        splash: false,
        stripe: 0,
        proxyProtocol: false,
      },
    });
  });

  it('show each option only where the engine takes it', async () => {
    answer(suggestion);
    openForm(row({}));
    const encryption = await screen.findByLabelText('Extra encryption');
    expect(listSelectOptions(encryption.id)).toHaveLength(4);
    expect((screen.getByLabelText('Pad the first records') as HTMLButtonElement).disabled).toBe(
      true,
    );
    chooseSelectOption(encryption.id, 'Stealth');
    await waitFor(() =>
      expect((screen.getByLabelText('Pad the first records') as HTMLButtonElement).disabled).toBe(
        false,
      ),
    );
    chooseProtocol('vision');
    await waitFor(() => expect(fieldLabels()).toContain('Cover site'));
    expect(fieldLabels()).not.toContain('Pad the first records');
    expect(fieldLabels()).not.toContain('Sockets per connection');
    expect(listSelectOptions(screen.getByLabelText('Extra encryption').id)).toHaveLength(3);
    chooseProtocol('spoof');
    await waitFor(() => expect(fieldLabels()).toContain('Packets pass for'));
    expect(fieldLabels()).toContain("Other server's address");
    expect(fieldLabels()).not.toContain('Side that connects');
  });

  it('say which program one of them needs, and take its archive', async () => {
    answer({
      ...suggestion,
      '/panel/api/tunnels/engines': {
        arch: 'amd64',
        v1: true,
        v2: true,
        folder: '/usr/local/manifold/bin/helpers',
        helpers: [
          {
            tool: 'xray',
            version: 'v26.3.27',
            archive: 'Xray.zip',
            url: 'https://example.com/Xray.zip',
            arch: 'amd64',
            installed: true,
          },
          {
            tool: 'naive',
            version: 'v154',
            archive: 'naiveproxy.tar.xz',
            url: 'https://example.com/naiveproxy.tar.xz',
            arch: 'amd64',
            installed: false,
            error: 'could not be downloaded',
          },
        ],
      },
    });
    openForm(
      row({
        settings: { engine: 2, transport: 'native', dialer: 'client', port: 443, remoteAddr: 'r' },
      }),
    );
    expect(await screen.findByText(/This protocol runs NaiveProxy beside BackPack/)).toBeTruthy();
    expect(screen.getByText('https://example.com/naiveproxy.tar.xz')).toBeTruthy();
    const input = document.querySelector('input[type=file]') as HTMLInputElement;
    fireEvent.change(input, { target: { files: [new File(['x'], 'naiveproxy.tar.xz')] } });
    await waitFor(() =>
      expect(
        vi
          .mocked(HttpUtil.post)
          .mock.calls.some(([url]) => url === '/panel/api/tunnels/helpers/install'),
      ).toBe(true),
    );
    const [, form] = vi
      .mocked(HttpUtil.post)
      .mock.calls.find(([url]) => url === '/panel/api/tunnels/helpers/install')!;
    expect((form as FormData).get('tool')).toBe('naive');
  });
});

describe('a tunnel still on BackPack 1.8', () => {
  // An old row has no engine; the form must neither give it one nor offer it what 1.8 lacks.
  it('keeps its own transports and stays on 1.8 when it is saved', async () => {
    answer();
    const onClose = openForm(
      row({ settings: { transport: 'tcpmux', port: 8443, remoteAddr: 'r.example', token: 'x' } }),
    );
    expect(await screen.findByText('BackPack reverse · BackPack 1.8.5')).toBeTruthy();
    expect(fieldLabels()).not.toContain('Protocol');
    expect(fieldLabels()).not.toContain('Tuning profile');
    expect(listSelectOptions(screen.getByLabelText('Transport').id)).toContain('wssmux');
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(onClose).toHaveBeenCalledWith(true));
    const body = saved() as { settings: Record<string, unknown> };
    expect(body.settings.engine ?? 0).toBe(0);
    expect(body.settings.transport).toBe('tcpmux');
  });

  it('is moved with what changes said first, and the code to carry shown after', async () => {
    const upgrades = [
      {
        id: 3,
        name: 'uk',
        role: 'client',
        from: 'l3:udp',
        to: 'l3:awg',
        changes: ['protocol'],
        relayId: 0,
      },
      {
        id: 4,
        name: 'de',
        role: 'client',
        from: 'reverse:tcp',
        to: 'reverse:tcp',
        changes: [],
        relayId: 9,
      },
      {
        id: 5,
        name: 'nl',
        role: 'client',
        from: 'l3:udp',
        to: '',
        changes: [],
        relayId: 0,
        error: 'nothing close',
      },
    ];
    answer({ '/panel/api/tunnels/upgrades': upgrades });
    vi.mocked(HttpUtil.post).mockResolvedValue(
      new Msg(true, '', [{ id: 3, name: 'uk', code: 'manifold-tunnel://new' }]),
    );
    const onMoved = vi.fn();
    renderWithProviders(
      <TunnelUpgradeModal
        open
        relays={[{ id: 9, name: 'tehran', url: '', version: '', createdAt: 0 }]}
        onMoved={onMoved}
        onClose={vi.fn()}
      />,
    );
    expect(
      await screen.findByText('BackPack 2.1 has no L3 udp; AmneziaWG is the nearest.'),
    ).toBeTruthy();
    expect(screen.getByText('Both ends change at once, through tehran.')).toBeTruthy();
    expect(screen.getByText('nothing close')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Move nl' })).toBeNull();
    expect(screen.getByRole('button', { name: 'Move all (2)' })).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Move uk' }));
    await waitFor(() => expect(onMoved).toHaveBeenCalled());
    expect(vi.mocked(HttpUtil.post).mock.calls.at(-1)!.slice(0, 2)).toEqual([
      '/panel/api/tunnels/upgrade',
      { ids: [3] },
    ]);
    const code = await screen.findByLabelText('Pairing code');
    expect((code as HTMLInputElement).value).toBe('manifold-tunnel://new');
  });
});

describe('BackPack 2 tunnels in the lists', () => {
  it('are named by release and protocol, and by the address both ends hold', () => {
    const v1 = row({ settings: { transport: 'tcp', port: 1 } });
    const spoof = row({
      kind: 'l3',
      settings: {
        engine: 2,
        carrier: 'spoof',
        dialer: 'server',
        port: 7000,
        remoteAddr: '198.51.100.7',
      },
    });
    expect(tunnelLabel(v1)).toBe('BackPack 1.8 · tcp');
    expect(tunnelLabel(row({}))).toBe('BackPack 2.1 · tcpmux');
    expect(tunnelLabel(row({ kind: 'gre', settings: {} }))).toBe('GRE');
    expect(endpointOf(spoof)).toBe('198.51.100.7:7000');
  });

  // The relay page said pck on BackPack 2 sent its ports to a tunnel address it does not have.
  it('list the ports they wait on and send ports where the engine does', () => {
    const relayEnd = (settings: TunnelView['settings'], kind = 'l3') =>
      portMap([row({ kind, role: 'server', settings })], []);
    const pck = relayEnd({
      engine: 2,
      carrier: 'pck',
      dialer: 'server',
      port: 8443,
      forwards: [{ listen: '443', proto: 'tcp' }],
    });
    expect(pck.map((r) => [r.source, r.listen, r.target])).toEqual([['forward', '443', ':443']]);
    const awg = relayEnd({
      engine: 2,
      carrier: 'awg',
      dialer: 'client',
      port: 8443,
      peerIp: '10.80.0.2',
      forwards: [{ listen: '443', proto: 'tcp' }],
    });
    expect(awg.map((r) => [r.source, r.listen, r.proto, r.target])).toEqual([
      ['forward', '443', 'tcp', '10.80.0.2:443'],
      ['carrier', '8443', 'udp', 'AmneziaWG'],
    ]);
  });

  it('take common ports as far as the transport carries them', () => {
    const wg = [
      { listen: '443', proto: 'tcp' },
      { listen: '51820', proto: 'udp' },
      { listen: '1194', proto: 'both' },
    ];
    expect(addPorts('', wg, 'reverse', 'tcpmux', { engine: 2 })).toBe('443, 51820/udp, 1194/both');
    expect(addPorts('', wg, 'reverse', 'vision', { engine: 2 })).toBe('443, 1194');
    expect(addPorts('', wg, 'reverse', 'tcpmux')).toBe('443, 51820/both, 1194/both');
    expect(addPorts('', wg, 'l3', '', { engine: 2, carrier: 'awg' })).toBe(
      '443, 51820/both, 1194/both',
    );
  });
});
