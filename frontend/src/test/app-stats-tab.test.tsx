import { describe, expect, it, vi } from 'vitest';
import { fireEvent, screen, waitFor } from '@testing-library/react';

import AppStatsTab from '@/pages/settings/AppStatsTab';
import { HttpUtil, Msg } from '@/utils';
import { makeTestQueryClient, renderWithProviders } from './test-utils';

const STATS = [
  {
    locationId: 1,
    location: 'Germany',
    countryCode: 'DE',
    protocol: 'wireguard',
    network: 'other',
    carrier: '',
    attempts: 4,
    successes: 0,
    successRate: 0,
    avgMs: 0,
    topError: 'timeout',
    lastAt: 1767225600000,
  },
  {
    locationId: 0,
    location: '',
    countryCode: '',
    protocol: 'vless',
    network: 'cellular',
    carrier: 'MCI',
    attempts: 10,
    successes: 9,
    successRate: 90,
    avgMs: 1840,
    topError: 'no_traffic',
    lastAt: 1767225600000,
  },
];

describe('AppStatsTab', () => {
  it('lists each path with its network, rate and error, and asks for the period chosen', async () => {
    const get = vi.spyOn(HttpUtil, 'get').mockResolvedValue(new Msg(true, '', STATS));
    renderWithProviders(<AppStatsTab enabled />, { queryClient: makeTestQueryClient() });

    expect(await screen.findByText('Germany')).toBeTruthy();
    expect(screen.getByText('Other')).toBeTruthy();
    expect(screen.getByText('Mobile data · MCI')).toBeTruthy();
    expect(screen.getByText('Fastest (no location)')).toBeTruthy();
    expect(screen.getByText('1.8 s')).toBeTruthy();
    expect(screen.getByText('timeout')).toBeTruthy();
    expect(get).toHaveBeenLastCalledWith('/panel/api/app/stats', { hours: 24 }, { silent: true });

    fireEvent.click(screen.getByText('7 days'));
    await waitFor(() =>
      expect(get).toHaveBeenLastCalledWith(
        '/panel/api/app/stats',
        { hours: 168 },
        { silent: true },
      ),
    );
  });

  it('warns while the app does not send results', async () => {
    vi.spyOn(HttpUtil, 'get').mockResolvedValue(new Msg(true, '', []));
    renderWithProviders(<AppStatsTab enabled={false} />, { queryClient: makeTestQueryClient() });
    expect(
      await screen.findByText('Connection stats is off in App settings, so apps send nothing new.'),
    ).toBeTruthy();
  });
});
