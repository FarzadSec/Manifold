import { fireEvent, screen, waitFor } from '@testing-library/react';
import '@testing-library/jest-dom/vitest';
import * as OTPAuth from 'otpauth';
import { afterEach, expect, it, vi } from 'vitest';

import AccountModal from '@/layouts/AccountModal';
import { AllSetting } from '@/models/setting';
import EmailTab from '@/pages/settings/EmailTab';
import { HttpUtil, Msg } from '@/utils';
import { makeTestQueryClient, renderWithProviders } from './test-utils';

const SECRET = 'JBSWY3DPEHPK3PXP';

afterEach(() => {
  vi.restoreAllMocks();
});

function signedInAs(me: Record<string, unknown>) {
  vi.spyOn(HttpUtil, 'get').mockImplementation(async (url: string) => {
    if (url === '/panel/api/access/me')
      return new Msg(true, '', { username: 'boss', tier: 'admin', permissions: [], ...me });
    return new Msg(true, '', { secret: SECRET, uri: '' });
  });
  return vi.spyOn(HttpUtil, 'post');
}

// Two-factor locks its person out in the wrong hands, so the panel asks for the current password;
// a mistyped one keeps the dialog, with the secret already in the authenticator, open.
it('asks for the current password to switch two-factor on', async () => {
  const post = signedInAs({ twoFactorEnabled: false });
  post.mockResolvedValueOnce(new Msg(false, 'the current password is wrong'));
  post.mockResolvedValue(new Msg(true, ''));
  renderWithProviders(<AccountModal open onClose={() => undefined} />, {
    queryClient: makeTestQueryClient(),
  });
  fireEvent.click(await screen.findByRole('button', { name: 'Turn on' }));
  const code = new OTPAuth.TOTP({ secret: SECRET }).generate();
  fireEvent.change(await screen.findByLabelText('Code'), { target: { value: code } });
  const dialogs = screen.getAllByRole('dialog');
  const confirm = screen.getByRole('button', { name: 'Confirm' });
  expect(confirm).toBeDisabled();

  const passwords = screen.getAllByLabelText('Current password');
  const password = passwords[passwords.length - 1];
  fireEvent.change(password, { target: { value: 'typo' } });
  fireEvent.click(confirm);
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
  expect(screen.getAllByRole('dialog')).toHaveLength(dialogs.length);

  fireEvent.change(password, { target: { value: 'right-password' } });
  await waitFor(() => expect(confirm).toBeEnabled());
  fireEvent.click(confirm);
  await waitFor(() => expect(post).toHaveBeenCalledTimes(2));
  expect(post.mock.calls[1]).toMatchObject([
    '/panel/api/access/me/twoFactor',
    { enable: true, secret: SECRET, code, password: 'right-password' },
    expect.anything(),
  ]);
});

// The server refuses these fields to an account that does not manage the admins, and refuses the
// whole form with them, so they are not open for typing.
it('greys out the mail server for an account that is no full admin', async () => {
  signedInAs({ fullAdmin: false });
  renderWithProviders(<EmailTab allSetting={new AllSetting()} updateSetting={() => undefined} />, {
    queryClient: makeTestQueryClient(),
  });
  await waitFor(() => expect(screen.getByLabelText('SMTP Host')).toBeDisabled());
  expect(screen.getByLabelText('Recipients')).toBeDisabled();
  expect(screen.getByLabelText('SMTP Sender Name')).toBeEnabled();
});
