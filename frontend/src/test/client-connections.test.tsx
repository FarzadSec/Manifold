import { afterEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, screen, waitFor } from '@testing-library/react';

import ClientInfoModal from '@/pages/clients/ClientInfoModal';
import type { ClientRecord, InboundOption } from '@/hooks/useClients';
import type { ClientLimits } from '@/generated/types';
import { HttpUtil, Msg } from '@/utils';
import { renderWithProviders } from './test-utils';

const inbound: InboundOption = {
  id: 7,
  tag: 'ovpn-de',
  remark: 'Germany',
  port: 1194,
  protocol: 'openvpn',
};

const client: ClientRecord = {
  email: 'ali ce',
  subId: 'sub-1',
  enable: true,
  inboundIds: [7],
  userLimit: 1,
  limitIp: 3,
  limitHwid: 0,
  speedLimit: 20,
};

const answer: ClientLimits = {
  userLimit: 1,
  users: 1,
  limitIp: 3,
  ips: 2,
  limitHwid: 0,
  devices: 4,
  speedLimit: 20,
  unanswered: ['nl-ams-1'],
  connections: [
    {
      id: 'l2tp/9#1/4',
      node: 5,
      nodeName: 'de-fra-1',
      protocol: 'l2tp',
      inboundName: 'Berlin',
      address: '10.9.0.3',
      remote: '',
      since: 1782386400000,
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
};

function openWindow(limits: ClientLimits, permissions: string[]) {
  vi.spyOn(HttpUtil, 'get').mockImplementation(async (url: string) => {
    if (url === '/panel/api/clients/limits/ali%20ce') return new Msg(true, '', limits);
    if (url === '/panel/api/access/me')
      return new Msg(true, '', { username: 'x', tier: 'admin', isOwner: false, permissions });
    return new Msg(true, '', []);
  });
  renderWithProviders(
    <ClientInfoModal
      open
      client={client}
      inboundsById={{ 7: inbound }}
      isOnline
      onOpenChange={() => {}}
    />,
  );
}

function rowOf(label: string): string {
  const cell = screen.getAllByText(label).find((el) => el.tagName === 'TD');
  return cell?.nextElementSibling?.textContent ?? '';
}

afterEach(() => vi.restoreAllMocks());

describe('client connections and limits', () => {
  it('shows what is used of each limit, who holds the seat and why somebody was refused', async () => {
    openWindow(answer, ['users:read', 'users:write']);
    await screen.findByText(/Berlin · de-fra-1/);
    expect(rowOf('User limit')).toBe('1 / 1');
    expect(rowOf('IP limit')).toBe('2 / 3');
    expect(rowOf('HWID Limit')).toBe('4 / ∞');
    expect(rowOf('Speed limit')).toBe('20 Mbps');
    expect(screen.getByText('Not answering')).toBeTruthy();
    expect(screen.getByText(/No answer from nl-ams-1/)).toBeTruthy();
    expect(screen.getByText('User limit reached: another device was connected')).toBeTruthy();
    expect(screen.getByText('203.0.113.77')).toBeTruthy();
  });

  it('ends the chosen session on the server it is on and reads the list again', async () => {
    const post = vi.spyOn(HttpUtil, 'post').mockResolvedValue(new Msg(true, '', null));
    openWindow(answer, ['users:read', 'users:write']);
    fireEvent.click(await screen.findByRole('button', { name: 'Disconnect' }));
    const confirm = await screen.findByText('Disconnect this device?');
    openWindowAnswers({ ...answer, connections: [] });
    const popup = confirm.closest('.ant-popover') as HTMLElement;
    fireEvent.click(popup.querySelector('.ant-btn-primary, .ant-btn-dangerous') as HTMLElement);
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/panel/api/clients/disconnect/ali%20ce',
        { id: 'l2tp/9#1/4', node: 5 },
        expect.anything(),
      ),
    );
    await screen.findByText('No open OpenVPN, L2TP or WireGuard connection.');
  });

  it('gives an account that may only read no button to disconnect', async () => {
    openWindow(answer, ['users:read']);
    await screen.findByText(/Berlin · de-fra-1/);
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Disconnect' })).toBeNull());
  });
});

function openWindowAnswers(limits: ClientLimits) {
  vi.mocked(HttpUtil.get).mockImplementation(async (url: string) =>
    url.startsWith('/panel/api/clients/limits/')
      ? new Msg(true, '', limits)
      : new Msg(true, '', []),
  );
}
