import { describe, expect, it, vi } from 'vitest';
import { waitFor } from '@testing-library/react';

import EngineFailuresAlert from '@/pages/inbounds/EngineFailuresAlert';
import { HttpUtil, Msg } from '@/utils';
import { makeTestQueryClient, renderWithProviders } from './test-utils';

const inbounds = [
  { id: 4, remark: 'Germany', tag: 'inbound-1194' },
  { id: 9, remark: '', tag: 'inbound-51820' },
];

const failure = (inboundId: number, reason: string) => ({
  inboundId,
  reason,
  attempts: 2,
  since: 1_735_000_000_000,
  nextTry: 1_735_000_010_000,
});

function answer(openvpn: unknown[], wireguard: unknown[]) {
  return vi.spyOn(HttpUtil, 'get').mockResolvedValue(
    new Msg(true, '', [
      { protocol: 'openvpn', installed: true, package: 'openvpn', failures: openvpn },
      { protocol: 'wireguard', installed: true, package: 'wireguard-tools', failures: wireguard },
    ]),
  );
}

describe('inbounds that do not run', () => {
  it('names each one and gives the reason of its engine', async () => {
    answer(
      [failure(4, 'openvpn: Address already in use')],
      [failure(9, 'wireguard: no such device')],
    );
    const { getByRole } = renderWithProviders(<EngineFailuresAlert inbounds={inbounds} />, {
      queryClient: makeTestQueryClient(),
    });
    await waitFor(() => expect(getByRole('alert').textContent).toContain('Germany'));
    const text = getByRole('alert').textContent;
    expect(text).toContain('Germany — openvpn: Address already in use');
    expect(text).toContain('inbound-51820 — wireguard: no such device');
  });

  it('leaves nothing on the page while every inbound runs', async () => {
    const get = answer([], []);
    const { container } = renderWithProviders(<EngineFailuresAlert inbounds={inbounds} />, {
      queryClient: makeTestQueryClient(),
    });
    await waitFor(() => expect(get).toHaveBeenCalled());
    expect(container.querySelector('.ant-col')).toBeNull();
  });
});
