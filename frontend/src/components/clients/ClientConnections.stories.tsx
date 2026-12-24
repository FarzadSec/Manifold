import type { Meta, StoryObj } from '@storybook/react-vite';

import ClientConnections from './ClientConnections';

const meta = {
  title: 'Clients/ClientConnections',
  component: ClientConnections,
  tags: ['autodocs'],
  parameters: {
    docs: {
      description: {
        component:
          'The sessions that count against a client’s user limit, each with a button to end it, and why the client was refused in the last day.',
      },
    },
  },
  argTypes: {
    limits: { description: 'The answer of `GET /panel/api/clients/limits/:email`.' },
    canDisconnect: { description: 'Whether the account may change clients.' },
    disconnecting: { description: 'Id of the session being ended, or an empty string.' },
    formatDate: { description: 'Formats a time in the calendar the panel is set to.' },
    onDisconnect: { description: 'Called with the id and node of the session to end.' },
  },
  args: {
    canDisconnect: true,
    disconnecting: '',
    formatDate: (ts: number) => new Date(ts).toISOString().slice(0, 16).replace('T', ' '),
    onDisconnect: () => {},
    limits: {
      userLimit: 2,
      users: 1,
      limitIp: 0,
      ips: 0,
      limitHwid: 0,
      devices: 1,
      speedLimit: 20,
      unanswered: ['nl-ams-1'],
      connections: [
        {
          id: 'openvpn/3#1/12',
          node: 0,
          nodeName: '',
          protocol: 'openvpn',
          inboundName: 'Germany',
          address: '10.8.0.6',
          remote: '203.0.113.9',
          since: 1782386400000,
          gone: false,
        },
        {
          id: 'l2tp/9#1/4',
          node: 5,
          nodeName: 'de-fra-1',
          protocol: 'l2tp',
          inboundName: 'Berlin',
          address: '10.9.0.3',
          remote: '',
          since: 1782388400000,
          gone: true,
        },
      ],
      refusals: [
        {
          node: 0,
          nodeName: '',
          protocol: 'openvpn',
          inboundName: 'Germany',
          remote: '203.0.113.77',
          reason: 'userLimit',
          first: 1782388800000,
          last: 1782389400000,
          count: 4,
        },
      ],
    },
  },
} satisfies Meta<typeof ClientConnections>;

export default meta;

type Story = StoryObj<typeof meta>;

export const InUse: Story = {};

export const ReadOnly: Story = { args: { canDisconnect: false } };
