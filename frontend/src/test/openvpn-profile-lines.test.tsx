import '@testing-library/jest-dom/vitest';
import { screen, waitFor } from '@testing-library/react';
import { Form } from 'antd';
import { FormProvider, useForm } from 'react-hook-form';
import { afterEach, expect, it, vi } from 'vitest';

import OpenvpnFields from '@/pages/inbounds/form/protocols/openvpn';
import type { InboundFormValues } from '@/schemas/forms/inbound-form';
import { HttpUtil, Msg } from '@/utils';
import { makeTestQueryClient, renderWithProviders } from './test-utils';

afterEach(() => {
  vi.restoreAllMocks();
});

const stored = 'sndbuf 0\nmanagement 0.0.0.0 7505';

function Harness() {
  const methods = useForm<InboundFormValues>({
    defaultValues: { settings: { server: { clientDirectives: stored } } } as never,
  });
  return (
    <FormProvider {...methods}>
      <Form>
        <OpenvpnFields />
      </Form>
    </FormProvider>
  );
}

// M3: lines an older panel saved stay in the inbound but reach no profile; the form says which and why.
it('names the extra profile lines that profiles leave out, with the reason', async () => {
  const post = vi.spyOn(HttpUtil, 'post').mockImplementation(async (url: string) =>
    url === '/panel/api/server/openvpnProfileLines'
      ? new Msg(true, '', [
          {
            line: 'management 0.0.0.0 7505',
            reason: '"management 0.0.0.0 7505" is not a connection setting',
          },
        ])
      : new Msg(false, ''),
  );
  renderWithProviders(<Harness />, { queryClient: makeTestQueryClient() });

  await waitFor(() =>
    expect(screen.getByText('"management 0.0.0.0 7505" is not a connection setting')).toBeVisible(),
  );
  expect(post).toHaveBeenCalledWith(
    '/panel/api/server/openvpnProfileLines',
    { lines: stored },
    { silent: true },
  );
});
