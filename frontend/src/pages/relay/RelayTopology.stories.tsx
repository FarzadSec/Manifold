import type { Meta, StoryObj } from '@storybook/react-vite';
import { expect, fn, userEvent, within } from 'storybook/test';

import type { TunnelGroupView, TunnelView } from '@/generated/types';
import RelayTopology from './RelayTopology';
import './RelayOverview.css';

function end(id: number, state: string, over: Partial<TunnelView> = {}): TunnelView {
  return {
    id,
    pairId: `p${id}`,
    name: `origin-${id}`,
    kind: 'gre',
    role: 'server',
    enable: true,
    relayId: 0,
    settings: { remoteAddr: `198.51.100.${id}`, peerIp: '10.80.0.2' },
    createdAt: 0,
    updatedAt: 0,
    status: { id, state, latencyMs: 30, loss: 0, rxBytes: 0, txBytes: 0, since: 0 },
    ...over,
  };
}

const tunnels: TunnelView[] = [
  end(1, 'up', { name: 'de-gre' }),
  end(2, 'up', {
    name: 'de-wss',
    kind: 'reverse',
    settings: { remoteAddr: '198.51.100.1', transport: 'wssmux', port: 443 },
  }),
  end(3, 'degraded', {
    name: 'nl-l3',
    kind: 'l3',
    settings: { remoteAddr: '198.51.100.3', carrier: 'quic', port: 8443 },
  }),
  end(4, 'down', { name: 'fi-ipip', kind: 'ipip' }),
  end(5, 'up', { name: 'tr-sit', kind: 'sit', enable: false }),
];

const groups: TunnelGroupView[] = [
  {
    id: 1,
    name: 'web',
    mode: 'balance',
    members: [3, 4],
    backups: [],
    weights: [],
    draining: [],
    enable: true,
    forwards: [{ listen: '443', proto: 'tcp' }],
    pairId: '',
    relayId: 0,
    sticky: false,
    createdAt: 0,
  },
];

const meta = {
  title: 'Relay/Topology',
  component: RelayTopology,
  tags: ['autodocs'],
  parameters: {
    layout: 'padded',
    docs: {
      description: {
        component:
          "The relay overview's live graph: this relay in the middle, one node per other server, one edge per tunnel end coloured by its state and as thick as its throughput, and each group drawn as a cluster around its servers.",
      },
    },
  },
  argTypes: {
    tunnels: { description: 'The tunnel ends of this relay, with their live status.' },
    groups: { description: 'The tunnel groups; those placed on another relay are not drawn.' },
    rates: { description: 'Each tunnel’s current receive and send rate in bytes per second.' },
    compact: { description: 'Narrow screens: shorter labels, edge labels only for a few edges.' },
  },
  args: {
    tunnels,
    groups,
    rates: new Map([
      [1, { rx: 40 * 1024 * 1024, tx: 3 * 1024 * 1024 }],
      [2, { rx: 900 * 1024, tx: 120 * 1024 }],
      [3, { rx: 12 * 1024, tx: 30 * 1024 }],
    ]),
    relayLabel: 'relay.example.com',
    onSelectTunnel: fn(),
    onSelectPeer: fn(),
  },
} satisfies Meta<typeof RelayTopology>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Live: Story = {
  play: async ({ canvasElement, args }) => {
    const canvas = within(canvasElement);
    await expect(canvas.getByText('web · balance · 1 of 2 carrying')).toBeVisible();
    await userEvent.click(canvas.getByRole('button', { name: /^fi-ipip/ }));
    await expect(args.onSelectTunnel).toHaveBeenCalledWith(4);
  },
};

export const Compact: Story = {
  args: { compact: true },
};
