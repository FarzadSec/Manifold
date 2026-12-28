import { fireEvent, screen, waitFor } from '@testing-library/react';
import '@testing-library/jest-dom/vitest';
import { afterEach, describe, expect, it, vi } from 'vitest';

import type { XraySettingsValue } from '@/hooks/useXraySetting';
import NodeFormModal from '@/pages/nodes/NodeFormModal';
import OutboundsTab from '@/pages/xray/outbounds/OutboundsTab';
import SubThemeField from '@/pages/settings/SubThemeField';
import { HttpUtil, Msg } from '@/utils';

import { makeTestQueryClient, renderWithProviders } from './test-utils';

afterEach(() => {
  vi.restoreAllMocks();
});

function signedInAs(fullAdmin: boolean) {
  vi.spyOn(HttpUtil, 'get').mockImplementation(async (url: string) =>
    url === '/panel/api/access/me'
      ? new Msg(true, '', { username: 'op', tier: 'operator', permissions: [], fullAdmin })
      : new Msg(true, '', []),
  );
}

function renderNodeForm() {
  renderWithProviders(
    <NodeFormModal
      open
      mode="add"
      node={null}
      testConnection={vi.fn()}
      fetchFingerprint={vi.fn()}
      fetchInbounds={vi.fn()}
      save={vi.fn()}
      onOpenChange={vi.fn()}
    />,
    { queryClient: makeTestQueryClient() },
  );
}

function renderSubscriptionForm() {
  renderWithProviders(
    <OutboundsTab
      templateSettings={{ outbounds: [] } as unknown as XraySettingsValue}
      setTemplateSettings={vi.fn()}
      outboundsTraffic={[]}
      outboundTestStates={{}}
      subscriptionTestStates={{}}
      testingAll={false}
      inboundTags={[]}
      isMobile={false}
      onResetTraffic={vi.fn()}
      onTest={vi.fn()}
      onTestSubscription={vi.fn()}
      onTestAll={vi.fn()}
      onShowWarp={vi.fn()}
      onShowNord={vi.fn()}
      onShowPia={vi.fn()}
    />,
    { queryClient: makeTestQueryClient() },
  );
  fireEvent.click(screen.getByRole('button', { name: /Subscriptions/ }));
}

// The server lifts the SSRF guard only for an account that runs the panel (P6-04), so the
// switch that asks for it is not offered to anyone else.
describe('allowing private addresses', () => {
  for (const [form, render] of [
    ['node', renderNodeForm],
    ['outbound subscription', renderSubscriptionForm],
  ] as const) {
    it(`is greyed out in the ${form} form for an account that is no full admin`, async () => {
      signedInAs(false);
      render();
      const toggle = await screen.findByLabelText('Allow private address');
      await waitFor(() => expect(toggle).toBeDisabled());
    });

    it(`stays open in the ${form} form for a full admin`, async () => {
      signedInAs(true);
      render();
      const toggle = await screen.findByLabelText('Allow private address');
      await waitFor(() =>
        expect(HttpUtil.get).toHaveBeenCalledWith('/panel/api/access/me', undefined, {
          silent: true,
        }),
      );
      expect(toggle).toBeEnabled();
    });
  }
});

// P6-07: the catalogue decides the page every customer is served, so only a full admin repoints it.
describe('the theme catalogue address', () => {
  for (const fullAdmin of [false, true]) {
    it(`is ${fullAdmin ? 'open to a full admin' : 'greyed out for anyone else'}`, async () => {
      signedInAs(fullAdmin);
      renderWithProviders(
        <SubThemeField value="" onChange={vi.fn()} catalogURL="" onCatalogURLChange={vi.fn()} />,
        { queryClient: makeTestQueryClient() },
      );
      fireEvent.click(screen.getByRole('button', { name: /Catalogue/ }));
      const input = await screen.findByLabelText('Catalogue address');
      await waitFor(() => expect(input.hasAttribute('disabled')).toBe(!fullAdmin));
    });
  }
});
