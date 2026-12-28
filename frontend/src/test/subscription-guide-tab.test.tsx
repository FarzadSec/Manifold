import { afterEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, screen, waitFor, within } from '@testing-library/react';

import SubscriptionGuideTab from '@/pages/settings/SubscriptionGuideTab';
import { AllSetting } from '@/models/setting';
import { HttpUtil, Msg } from '@/utils';
import type { GuideView } from '@/generated/types';
import { makeTestQueryClient, renderWithProviders } from './test-utils';

function guideView(): GuideView {
  const sections = [];
  for (const tab of ['v2ray', 'wireguard', 'openvpn', 'l2tp', 'app', 'browser']) {
    for (const platform of ['android', 'ios', 'windows', 'macos', 'linux']) {
      for (const lang of ['fa', 'en']) {
        sections.push({
          tab,
          platform,
          lang,
          custom: false,
          blocks: [
            { type: 'heading', text: `${tab}-${platform}-${lang}` },
            { type: 'paragraph', text: 'second' },
          ],
        });
      }
    }
  }
  return {
    sections,
    maxUploadMB: 100,
    media: [
      {
        id: 1,
        name: `${'a'.repeat(32)}.mp4`,
        title: 'android.mp4',
        kind: 'video',
        size: 1024,
        createdAt: 0,
      },
    ],
  };
}

function mockGuide() {
  vi.spyOn(HttpUtil, 'get').mockResolvedValue(new Msg(true, '', guideView()));
  return vi.spyOn(HttpUtil, 'post').mockResolvedValue(new Msg(true, '', null));
}

function renderTab() {
  renderWithProviders(
    <SubscriptionGuideTab allSetting={new AllSetting()} updateSetting={vi.fn()} />,
    {
      queryClient: makeTestQueryClient(),
    },
  );
}

afterEach(() => vi.restoreAllMocks());

const preview = () => screen.getByTestId('guide-preview');

describe('SubscriptionGuideTab', () => {
  it('reorders, edits and adds blocks with the preview following, then saves the section', async () => {
    const post = mockGuide();
    renderTab();
    expect(
      await within(preview()).findByRole('heading', { name: 'v2ray-android-fa' }),
    ).toBeTruthy();
    expect(preview().getAttribute('dir')).toBe('rtl');

    fireEvent.click(screen.getByRole('button', { name: 'Move down 1' }));
    const texts = () => Array.from(preview().querySelectorAll('h3, p')).map((el) => el.textContent);
    expect(texts()).toEqual(['second', 'v2ray-android-fa']);

    fireEvent.click(screen.getByRole('button', { name: 'Add a block' }));
    fireEvent.click(await screen.findByRole('menuitem', { name: 'App / download button' }));
    fireEvent.change(screen.getByLabelText('Button text'), { target: { value: 'دانلود' } });
    fireEvent.change(screen.getByLabelText('Link (http or https)'), {
      target: { value: 'javascript://x.com/%0A1' },
    });
    expect(screen.getByRole('alert').textContent).toBe('Give a full http:// or https:// link.');
    const save = screen.getByRole('button', { name: /Save this section/ });
    expect(save.hasAttribute('disabled')).toBe(true);

    fireEvent.change(screen.getByLabelText('Link (http or https)'), {
      target: { value: 'https://www.wireguard.com/install/' },
    });
    expect(
      within(preview())
        .getByRole('link', { name: /دانلود/ })
        .getAttribute('href'),
    ).toBe('https://www.wireguard.com/install/');
    fireEvent.click(save);
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/panel/api/subGuide/save',
        {
          tab: 'v2ray',
          platform: 'android',
          lang: 'fa',
          blocks: [
            { type: 'paragraph', text: 'second' },
            { type: 'heading', text: 'v2ray-android-fa' },
            { type: 'button', label: 'دانلود', url: 'https://www.wireguard.com/install/' },
          ],
        },
        expect.anything(),
      ),
    );
  });

  it('keeps an unsaved section while another is open and shows a picked video in the preview', async () => {
    mockGuide();
    renderTab();
    await within(preview()).findByRole('heading', { name: 'v2ray-android-fa' });
    fireEvent.click(screen.getByRole('button', { name: 'Remove 2' }));
    fireEvent.click(screen.getByText('English'));
    expect(within(preview()).getByRole('heading', { name: 'v2ray-android-en' })).toBeTruthy();
    expect(preview().getAttribute('dir')).toBe('ltr');
    fireEvent.click(screen.getByText('فارسی'));
    expect(screen.getByText('Unsaved changes')).toBeTruthy();
    expect(preview().querySelectorAll('h3, p')).toHaveLength(1);

    fireEvent.click(screen.getByRole('button', { name: 'Add a block' }));
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Video' }));
    fireEvent.mouseDown(screen.getByRole('combobox', { name: 'Choose an upload' }));
    fireEvent.click(await screen.findByTitle('android.mp4'));
    expect(preview().querySelector('video')?.getAttribute('src')).toBe(
      `/panel/api/subGuide/media/${'a'.repeat(32)}.mp4`,
    );
  });
});
