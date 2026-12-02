import { describe, expect, it, vi } from 'vitest';
import { screen } from '@testing-library/react';

import { TunnelQuality } from '@/pages/tunnels/TunnelPaths';
import type { TunnelView } from '@/generated/types';
import { HttpUtil, Msg } from '@/utils';
import { renderWithProviders } from './test-utils';

function reverse(over: Partial<TunnelView>): TunnelView {
  return {
    id: 7,
    pairId: 'abcdef0123456789abcdef01',
    name: 'de',
    kind: 'reverse',
    role: 'server',
    enable: true,
    relayId: 0,
    settings: { transport: 'tcpmux', port: 8443 },
    createdAt: 0,
    updatedAt: 0,
    ...over,
  };
}

const halfWorking = {
  id: 7,
  state: 'up',
  latencyMs: 42,
  loss: 0,
  rxBytes: 0,
  txBytes: 0,
  since: 0,
  paths: [
    { proto: 'tcp', state: 'down', latencyMs: 0, loss: 100, samples: [-1, -1, -1] },
    { proto: 'udp', state: 'up', latencyMs: 42, loss: 0, samples: [41, 42, 43] },
  ],
};

describe('tunnel paths', () => {
  it('shows which protocol crosses the tunnel and which does not', () => {
    renderWithProviders(<TunnelQuality tunnel={reverse({ status: halfWorking })} />);
    expect(screen.getByText('UDP 42 ms')).toBeTruthy();
    expect(screen.getByText('TCP Down')).toBeTruthy();
  });

  it("shows a reverse client end the relay's measurement, read from the relay it manages", async () => {
    vi.mocked(HttpUtil.get).mockImplementation(async (url: string) =>
      url === '/panel/api/tunnels/relays/3/tunnels'
        ? new Msg(true, '', [reverse({ id: 11, status: halfWorking })])
        : new Msg(true, '', []),
    );
    renderWithProviders(
      <TunnelQuality
        tunnel={reverse({
          role: 'client',
          relayId: 3,
          status: { ...halfWorking, paths: undefined },
        })}
      />,
    );
    expect(await screen.findByText('UDP 42 ms')).toBeTruthy();
    expect(screen.getByText('Measured on the relay')).toBeTruthy();
  });

  it('says a reverse client end of an unmanaged relay is measured there', () => {
    renderWithProviders(<TunnelQuality tunnel={reverse({ role: 'client' })} />);
    expect(screen.getByText(/measured from the relay/)).toBeTruthy();
  });
});
