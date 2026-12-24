import { afterEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, screen, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import { theme } from 'antd';
import type { GlobalToken } from 'antd';

import RelayTopology from '@/pages/relay/RelayTopology';
import RelayOverviewPage from '@/pages/relay/RelayOverviewPage';
import type { TunnelHistory, TunnelStatus, TunnelView } from '@/generated/types';
import { HttpUtil, Msg } from '@/utils';
import { renderWithProviders } from './test-utils';

// jsdom has no canvas for uPlot; these tests read the graph, the figures and the lists.
vi.mock('@/components/viz', () => ({ Sparkline: () => null }));

function end(id: number, state: string, over: Partial<TunnelView> = {}): TunnelView {
  return {
    id,
    pairId: `p${id}`,
    name: `t${id}`,
    kind: 'gre',
    role: 'server',
    enable: true,
    relayId: 0,
    settings: { remoteAddr: `192.0.2.${id}`, peerIp: '10.80.0.2' },
    createdAt: 0,
    updatedAt: 0,
    status: { id, state, latencyMs: 25, loss: 0, rxBytes: 0, txBytes: 0, since: 0 } as TunnelStatus,
    ...over,
  };
}

let token: GlobalToken;
function TokenProbe() {
  token = theme.useToken().token;
  return null;
}

function edgeLine(id: number): SVGPathElement {
  const edge = document.querySelector(`[data-tunnel="${id}"] .relay-edge-line`);
  if (!edge) throw new Error(`no edge for tunnel ${id}`);
  return edge as SVGPathElement;
}

describe('relay topology', () => {
  it('colours each tunnel by its state from the theme, and a server by its worst tunnel', () => {
    const tunnels = [
      end(1, 'up'),
      end(2, 'degraded'),
      end(3, 'error'),
      end(4, 'up', { enable: false }),
      end(5, 'up', { settings: { remoteAddr: '192.0.2.3' } }),
    ];
    renderWithProviders(
      <>
        <TokenProbe />
        <RelayTopology
          tunnels={tunnels}
          groups={[]}
          rates={new Map()}
          relayLabel="relay.example"
          onSelectTunnel={vi.fn()}
          onSelectPeer={vi.fn()}
        />
      </>,
    );
    expect(edgeLine(1).getAttribute('stroke')).toBe(token.colorSuccess);
    expect(edgeLine(2).getAttribute('stroke')).toBe(token.colorWarning);
    expect(edgeLine(3).getAttribute('stroke')).toBe(token.colorError);
    expect(edgeLine(4).getAttribute('stroke')).toBe(token.colorTextQuaternary);
    expect(edgeLine(4).getAttribute('stroke-dasharray')).toBe('5 5');
    // 192.0.2.3 carries an up tunnel and a failed one: its node shows the failure.
    const shared = document.querySelector('[data-peer="host:192.0.2.3"]')!;
    expect(shared.getAttribute('data-health')).toBe('down');
    expect(shared.querySelector('circle:not(.relay-pulse)')?.getAttribute('stroke')).toBe(
      token.colorError,
    );
  });

  it('shows an end that still answers on UDP but lost TCP as degraded, path by path', () => {
    const partial = end(1, 'up', {
      status: {
        id: 1,
        state: 'up',
        latencyMs: 42,
        loss: 0,
        rxBytes: 0,
        txBytes: 0,
        since: 0,
        paths: [
          { proto: 'udp', state: 'up', latencyMs: 42, loss: 0, samples: [] },
          { proto: 'tcp', state: 'down', latencyMs: 0, loss: 100, samples: [] },
        ],
      },
    });
    renderWithProviders(
      <>
        <TokenProbe />
        <RelayTopology
          tunnels={[partial]}
          groups={[]}
          rates={new Map()}
          relayLabel="relay"
          onSelectTunnel={vi.fn()}
          onSelectPeer={vi.fn()}
        />
      </>,
    );
    const edge = document.querySelector('[data-tunnel="1"]')!;
    expect(edge.getAttribute('data-health')).toBe('degraded');
    expect(edge.querySelector(':scope > title')?.textContent).toContain('UDP 42 ms · TCP Down');
    expect(edge.querySelector('[data-proto="udp"]')?.getAttribute('fill')).toBe(token.colorSuccess);
    expect(edge.querySelector('[data-proto="tcp"]')?.getAttribute('fill')).toBe(token.colorError);
  });

  it('draws a busier tunnel thicker and animates only the ones that carry traffic', () => {
    renderWithProviders(
      <RelayTopology
        tunnels={[end(1, 'up'), end(2, 'up'), end(3, 'down')]}
        groups={[]}
        rates={
          new Map([
            [1, { rx: 50 * 1024 * 1024, tx: 1024 }],
            [2, { rx: 2048, tx: 0 }],
            [3, { rx: 4096, tx: 0 }],
          ])
        }
        relayLabel="relay"
        onSelectTunnel={vi.fn()}
        onSelectPeer={vi.fn()}
      />,
    );
    const width = (id: number) => Number(edgeLine(id).getAttribute('stroke-width'));
    expect(width(1)).toBeGreaterThan(width(2));
    expect(width(2)).toBeGreaterThan(2);
    expect(document.querySelector('[data-tunnel="1"] .relay-flow-in')).not.toBeNull();
    expect(document.querySelector('[data-tunnel="3"] .relay-flow')).toBeNull();
  });

  it('opens a tunnel from its edge and a server from its node, by mouse and keyboard', () => {
    const onTunnel = vi.fn();
    const onPeer = vi.fn();
    renderWithProviders(
      <RelayTopology
        tunnels={[end(7, 'up')]}
        groups={[]}
        rates={new Map()}
        relayLabel="relay"
        onSelectTunnel={onTunnel}
        onSelectPeer={onPeer}
      />,
    );
    fireEvent.click(document.querySelector('[data-tunnel="7"]')!);
    expect(onTunnel).toHaveBeenCalledWith(7);
    fireEvent.keyDown(document.querySelector('[data-peer="host:192.0.2.7"]')!, { key: 'Enter' });
    expect(onPeer).toHaveBeenCalledWith('host:192.0.2.7');
  });

  it('draws a group as a cluster naming its mode and how many members carry its ports', () => {
    renderWithProviders(
      <RelayTopology
        tunnels={[end(1, 'up'), end(2, 'down'), end(3, 'up')]}
        groups={[
          {
            id: 1,
            name: 'web',
            mode: 'balance',
            members: [1, 2],
            backups: [],
            weights: [],
            draining: [],
            enable: true,
            forwards: [],
            pairId: '',
            relayId: 0,
            sticky: false,
            createdAt: 0,
          },
        ]}
        rates={new Map()}
        relayLabel="relay"
        onSelectTunnel={vi.fn()}
        onSelectPeer={vi.fn()}
      />,
    );
    expect(document.querySelector('.relay-cluster-label')?.textContent).toBe(
      'web · balance · 1 of 2 carrying',
    );
  });
});

describe('relay overview page', () => {
  afterEach(() => {
    vi.mocked(HttpUtil.get).mockReset();
  });

  function serve(tunnels: TunnelView[], history: TunnelHistory) {
    vi.mocked(HttpUtil.get).mockImplementation(async (url: string) => {
      if (url === '/panel/api/tunnels/list') return new Msg(true, '', tunnels);
      if (url === '/panel/api/tunnels/history') return new Msg(true, '', history);
      if (url === '/panel/api/tunnels/groups' || url === '/panel/api/tunnels/relays')
        return new Msg(true, '', []);
      return new Msg(true, '', {});
    });
  }

  it('shows a fresh relay how to pair instead of an empty graph', async () => {
    serve([], { step: 3, samples: [], changes: [] });
    renderWithProviders(
      <MemoryRouter>
        <RelayOverviewPage />
      </MemoryRouter>,
    );
    expect(await screen.findByText('Connect this relay')).toBeTruthy();
    expect(screen.queryByText('Topology')).toBeNull();
    expect(screen.queryByText('Port map')).toBeNull();
  });

  it('shows the live rate, the alerts and the latest state changes from the history', async () => {
    const down = end(2, 'down', { name: 'origin-b' });
    serve([end(1, 'up', { name: 'origin-a' }), down], {
      step: 3,
      samples: [
        {
          t: 1000,
          statuses: [
            { id: 1, state: 'up', latencyMs: 20, loss: 0, rxBytes: 0, txBytes: 0, since: 0 },
            { id: 2, state: 'up', latencyMs: 20, loss: 0, rxBytes: 0, txBytes: 0, since: 0 },
          ],
        },
        {
          t: 4000,
          statuses: [
            {
              id: 1,
              state: 'up',
              latencyMs: 20,
              loss: 0,
              rxBytes: 3 * 1024 * 1024,
              txBytes: 0,
              since: 0,
            },
            { id: 2, state: 'down', latencyMs: 0, loss: 100, rxBytes: 0, txBytes: 0, since: 3500 },
          ],
        },
      ],
      changes: [{ t: 3500, id: 2, from: 'up', to: 'down' }],
    });
    renderWithProviders(
      <MemoryRouter>
        <RelayOverviewPage />
      </MemoryRouter>,
    );
    await waitFor(() =>
      expect(screen.getByRole('group', { name: 'Throughput now' }).textContent).toContain(
        '1.00 MB/s',
      ),
    );
    expect(screen.getByRole('group', { name: 'Tunnels answering' }).textContent).toContain('1 / 2');
    expect(screen.getAllByRole('alert').map((a) => a.textContent)).toContain('origin-b is down');
    expect(screen.getByText('origin-b: Up → Down')).toBeTruthy();
  });
});
