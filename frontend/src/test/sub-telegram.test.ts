import { describe, expect, it, vi } from 'vitest';

import { connectMiniApp } from '@/pages/sub/telegram';

interface FakeWindow {
  location: { hash: string; href: string };
  TelegramWebviewProxy?: { postEvent: (type: string, data: string) => void };
  Telegram?: { WebView?: { receiveEvent?: (type: string, data: unknown) => void } };
  parent: unknown;
  addEventListener: (type: string, fn: (e: MessageEvent) => void) => void;
}

function telegramWindow(version: string, theme = { bg_color: '#17212b' }) {
  const posted: [string, unknown][] = [];
  const params = new URLSearchParams({
    tgWebAppData: 'query_id=1&user=%7B%7D&hash=abc',
    tgWebAppVersion: version,
    tgWebAppPlatform: 'android',
    tgWebAppThemeParams: JSON.stringify(theme),
  });
  const win: FakeWindow = {
    location: { hash: `#${params}`, href: `https://s.example.com/sub/abc#${params}` },
    TelegramWebviewProxy: { postEvent: (type, data) => posted.push([type, JSON.parse(data)]) },
    parent: null,
    addEventListener: vi.fn(),
  };
  win.parent = win;
  return { win, posted };
}

describe('connectMiniApp', () => {
  it('is null in an ordinary browser', () => {
    const win: {
      location: { hash: string; href: string };
      parent: unknown;
      addEventListener: () => void;
    } = {
      location: { hash: '#wireguard', href: '' },
      parent: null,
      addEventListener: vi.fn(),
    };
    win.parent = win;
    expect(connectMiniApp(win as unknown as Window)).toBeNull();
  });

  it('tells Telegram it is ready, fills the screen and follows its dark theme', () => {
    const { win, posted } = telegramWindow('7.2');
    const app = connectMiniApp(win as unknown as Window);
    expect(app?.dark).toBe(true);
    expect(posted.map(([type]) => type)).toEqual(['web_app_ready', 'web_app_expand']);
    expect(
      connectMiniApp(telegramWindow('7.2', { bg_color: '#ffffff' }).win as unknown as Window)?.dark,
    ).toBe(false);
  });

  // Telegram's WebView does not download a link by itself: from 8.0 it asks Telegram to, before
  // that the file opens in the phone's browser, which downloads it.
  it('downloads through Telegram from 8.0 and through the browser before', () => {
    const recent = telegramWindow('8.0');
    connectMiniApp(recent.win as unknown as Window)?.download(
      'https://s.example.com/sub/abc/wireguard/1',
      'Germany.conf',
    );
    expect(recent.posted.at(-1)).toEqual([
      'web_app_request_file_download',
      { url: 'https://s.example.com/sub/abc/wireguard/1', file_name: 'Germany.conf' },
    ]);
    const older = telegramWindow('7.10');
    connectMiniApp(older.win as unknown as Window)?.download(
      'https://s.example.com/sub/abc/wireguard/1',
      'Germany.conf',
    );
    expect(older.posted.at(-1)).toEqual([
      'web_app_open_link',
      { url: 'https://s.example.com/sub/abc/wireguard/1' },
    ]);
  });

  it('shows the back button while there is a step to go back to and hears its press', () => {
    const { win, posted } = telegramWindow('8.0');
    const app = connectMiniApp(win as unknown as Window);
    const pressed = vi.fn();
    app?.onBack(pressed);
    app?.setBackVisible(true);
    expect(posted.at(-1)).toEqual(['web_app_setup_back_button', { is_visible: true }]);
    win.Telegram?.WebView?.receiveEvent?.('back_button_pressed', null);
    expect(pressed).toHaveBeenCalledTimes(1);
  });
});
