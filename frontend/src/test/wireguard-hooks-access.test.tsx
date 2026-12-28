import '@testing-library/jest-dom/vitest';
import { screen, waitFor } from '@testing-library/react';
import { Form } from 'antd';
import { FormProvider, useForm } from 'react-hook-form';
import { afterEach, expect, it, vi } from 'vitest';

import WireguardFields from '@/pages/inbounds/form/protocols/wireguard';
import type { InboundFormValues } from '@/schemas/forms/inbound-form';
import { HttpUtil, Msg } from '@/utils';
import { makeTestQueryClient, renderWithProviders } from './test-utils';

afterEach(() => {
  vi.restoreAllMocks();
});

function Harness() {
  const methods = useForm<InboundFormValues>({
    defaultValues: { settings: { postUp: 'iptables -A FORWARD -i %i -j ACCEPT' } } as never,
  });
  return (
    <FormProvider {...methods}>
      <Form>
        <WireguardFields wgPubKey="" regenInboundWg={() => undefined} />
      </Form>
    </FormProvider>
  );
}

function renderAs(fullAdmin: boolean) {
  vi.spyOn(HttpUtil, 'get').mockImplementation(
    async () => new Msg(true, '', { username: 'op', tier: 'operator', permissions: [], fullAdmin }),
  );
  renderWithProviders(<Harness />, { queryClient: makeTestQueryClient() });
}

// wg-quick runs these as root and the server keeps them out of reach of an account that does not
// manage the admins (P5-01), so the form does not offer them for typing to such an account.
it('greys out the WireGuard hook commands for an account that is no full admin', async () => {
  renderAs(false);
  await waitFor(() => expect(screen.getByLabelText('PostUp')).toBeDisabled());
  expect(screen.getByLabelText('PreDown')).toBeDisabled();
  expect(screen.getByLabelText('MTU')).toBeEnabled();
});

it('leaves the WireGuard hook commands open to a full admin', async () => {
  renderAs(true);
  await waitFor(() => expect(screen.getByLabelText('PostUp')).toBeEnabled());
});
