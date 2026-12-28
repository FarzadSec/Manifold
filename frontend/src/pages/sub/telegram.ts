// Telegram Mini App bridge without telegram.org's script: the page must load with the VPN off.
// Events follow https://core.telegram.org/api/web-events.

type Handler = (data: unknown) => void;

interface TelegramWindow {
  location: { hash: string; href: string };
  parent: unknown;
  TelegramWebviewProxy?: { postEvent: (type: string, data: string) => void };
  external?: { notify?: (data: string) => void };
  Telegram?: { WebView?: { receiveEvent?: (type: string, data: unknown) => void } };
  addEventListener: (type: 'message', fn: (event: MessageEvent) => void) => void;
}

export interface MiniApp {
  version: string;
  platform: string;
  /** Telegram's theme is dark; null when it sent no colours. */
  dark: boolean | null;
  download: (url: string, fileName: string) => void;
  openLink: (url: string) => void;
  setBackVisible: (visible: boolean) => void;
  onBack: (handler: () => void) => () => void;
}

const WEB_ORIGIN = 'https://web.telegram.org';

export function versionAtLeast(version: string, wanted: string): boolean {
  const have = version.split('.').map(Number);
  const want = wanted.split('.').map(Number);
  for (let i = 0; i < Math.max(have.length, want.length); i++) {
    const a = have[i] || 0;
    const b = want[i] || 0;
    if (a !== b) return a > b;
  }
  return true;
}

function isDark(hex: unknown): boolean | null {
  if (typeof hex !== 'string' || !/^#[0-9a-f]{6}$/i.test(hex)) return null;
  const [r, g, b] = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255);
  return 0.2126 * r + 0.7152 * g + 0.0722 * b < 0.5;
}

function launchParams(hash: string): URLSearchParams | null {
  const params = new URLSearchParams(hash.replace(/^#/, ''));
  return params.has('tgWebAppVersion') || params.has('tgWebAppData') ? params : null;
}

export function connectMiniApp(target: Window = window): MiniApp | null {
  const win = target as unknown as TelegramWindow;
  const params = launchParams(win.location.hash);
  if (!params) return null;
  const version = params.get('tgWebAppVersion') || '6.0';
  let theme: Record<string, unknown> = {};
  try {
    theme = JSON.parse(params.get('tgWebAppThemeParams') || '{}');
  } catch {
    theme = {};
  }

  const post = (eventType: string, eventData: unknown = '') => {
    if (win.TelegramWebviewProxy) {
      win.TelegramWebviewProxy.postEvent(eventType, JSON.stringify(eventData));
    } else if (win.external?.notify) {
      win.external.notify(JSON.stringify({ eventType, eventData }));
    } else if (win.parent !== win) {
      (win.parent as Window).postMessage(JSON.stringify({ eventType, eventData }), WEB_ORIGIN);
    }
  };

  const handlers = new Map<string, Set<Handler>>();
  const receive = (type: string, data: unknown) => handlers.get(type)?.forEach((fn) => fn(data));
  win.Telegram = win.Telegram ?? {};
  win.Telegram.WebView = { ...win.Telegram.WebView, receiveEvent: receive };
  win.addEventListener('message', (event: MessageEvent) => {
    if (event.origin !== WEB_ORIGIN || typeof event.data !== 'string') return;
    try {
      const msg = JSON.parse(event.data) as { eventType?: string; eventData?: unknown };
      if (msg.eventType) receive(msg.eventType, msg.eventData);
    } catch {
      // Not one of Telegram's messages.
    }
  });

  post('web_app_ready');
  post('web_app_expand');

  const openLink = (url: string) => post('web_app_open_link', { url });
  return {
    version,
    platform: params.get('tgWebAppPlatform') || '',
    dark: isDark(theme.bg_color),
    openLink,
    download: (url, fileName) => {
      if (versionAtLeast(version, '8.0')) {
        post('web_app_request_file_download', { url, file_name: fileName });
      } else {
        openLink(url);
      }
    },
    setBackVisible: (visible) => post('web_app_setup_back_button', { is_visible: visible }),
    onBack: (handler) => {
      const set = handlers.get('back_button_pressed') ?? new Set<Handler>();
      handlers.set('back_button_pressed', set);
      set.add(handler);
      return () => set.delete(handler);
    },
  };
}
