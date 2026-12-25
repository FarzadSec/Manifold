import { fireEvent, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';

import type { NodeRecord } from '@/api/queries/useNodesQuery';
import { plainHttpUrl, sameServer } from '@/lib/net/plainHttp';
import NodeFormModal from '@/pages/nodes/NodeFormModal';
import { HttpUtil, Msg } from '@/utils';

import { makeTestQueryClient, renderWithProviders } from './test-utils';

const AGAIN = /Enter the API token again/;
const ACCEPT = 'I accept that this connection is not encrypted';

function renderForm(node: Partial<NodeRecord> | null) {
  vi.spyOn(HttpUtil, 'get').mockResolvedValue(new Msg(true, '', []));
  const testConnection = vi.fn().mockResolvedValue(new Msg(true, '', { status: 'online' }));
  const save = vi.fn().mockResolvedValue(new Msg(true, '', null));
  renderWithProviders(
    <NodeFormModal
      open
      mode={node ? 'edit' : 'add'}
      node={node as NodeRecord | null}
      testConnection={testConnection}
      fetchFingerprint={vi.fn()}
      fetchInbounds={vi.fn()}
      save={save}
      onOpenChange={vi.fn()}
    />,
    { queryClient: makeTestQueryClient() },
  );
  return { save, testConnection };
}

const stored: Partial<NodeRecord> = {
  id: 4,
  name: 'far',
  scheme: 'https',
  address: 'node.example.com',
  port: 2053,
  basePath: '/',
  hasApiToken: true,
  enable: true,
  tlsVerifyMode: 'verify',
};

const type = (label: string, value: string) =>
  fireEvent.change(screen.getByLabelText(label), { target: { value } });
const press = (name: string) => fireEvent.click(screen.getByRole('button', { name }));

describe('the node form and a stored token', () => {
  it('asks for the token again before it tests or saves another address', async () => {
    const { save, testConnection } = renderForm(stored);
    expect(screen.queryByText(AGAIN)).toBeNull();
    type('Address', 'other.example.com');
    press('Test Connection');
    await waitFor(() =>
      expect(screen.getByLabelText('API Token').getAttribute('aria-invalid')).toBe('true'),
    );
    expect(screen.getAllByText(AGAIN).length).toBeGreaterThan(0);
    expect(testConnection).not.toHaveBeenCalled();
    type('API Token', 'typed');
    press('Save');
    await waitFor(() => expect(save).toHaveBeenCalled());
    expect(save.mock.calls[0][0]).toMatchObject({
      address: 'other.example.com',
      apiToken: 'typed',
    });
  });

  it('keeps the stored token for a new name', async () => {
    const { save } = renderForm(stored);
    type('Name', 'renamed');
    press('Save');
    await waitFor(() => expect(save).toHaveBeenCalled());
    expect(save.mock.calls[0][0]).not.toHaveProperty('apiToken');
  });

  it('warns about a node on http that exists, and lets it be saved', async () => {
    const { save } = renderForm({ ...stored, scheme: 'http', tlsVerifyMode: 'skip' });
    expect(screen.getByText(/http:\/\/ is not encrypted/)).toBeTruthy();
    expect(screen.queryByLabelText(ACCEPT)).toBeNull();
    press('Save');
    await waitFor(() => expect(save).toHaveBeenCalled());
  });

  it('takes a node moved on http only once the admin accepts it', async () => {
    const { save, testConnection } = renderForm({
      ...stored,
      scheme: 'http',
      tlsVerifyMode: 'skip',
    });
    type('Address', '203.0.113.9');
    type('API Token', 'typed');
    press('Save');
    expect(await screen.findByText(/tick this box/)).toBeTruthy();
    expect(testConnection).not.toHaveBeenCalled();
    fireEvent.click(screen.getByLabelText(ACCEPT));
    press('Save');
    await waitFor(() => expect(save).toHaveBeenCalled());
    expect(save.mock.calls[0][0]).toMatchObject({ scheme: 'http', allowPlainHttp: true });
  });
});

describe('panel addresses', () => {
  it('knows which http addresses cross a public network', () => {
    const open = [
      'http://relay.example.com/',
      'http://203.0.113.9:2053/',
      'http://[2001:db8::1]/',
      'http://10.0.0.1.example.com/',
      'http://172.32.0.1/',
    ];
    const closed = [
      'https://relay.example.com/',
      'http://127.0.0.1:2053/',
      'http://[::1]/',
      'http://localhost/',
      'http://10.80.0.1/',
      'http://172.16.0.1/',
      'http://192.168.1.2/',
      'http://100.64.0.9/',
      'http://[fd00::2]/',
      '',
    ];
    expect(open.filter((u) => !plainHttpUrl(u))).toEqual([]);
    expect(closed.filter(plainHttpUrl)).toEqual([]);
  });

  it('takes another path for the same server and another port for another', () => {
    expect(sameServer('https://A.example:2053/x/', 'https://a.example:2053/y/')).toBe(true);
    expect(sameServer('https://a.example:2053/', 'https://a.example:2054/')).toBe(false);
    expect(sameServer('https://a.example/', 'http://a.example/')).toBe(false);
  });
});
