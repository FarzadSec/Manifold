import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, screen, within } from '@testing-library/react';

import { SubPageView } from '@/pages/sub/SubPage';
import type { MiniApp } from '@/pages/sub/telegram';
import { renderWithProviders } from './test-utils';

const ANDROID =
  'Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 Chrome/128.0 Mobile Safari/537.36';
const SUB = 'https://s.example.com:2096/sub/abc';

const data: SubPageData = {
  sId: 'abc',
  enabled: true,
  subUrl: SUB,
  links: [
    'vless://11111111-2222-4333-8444-555555555555@de.example.com:443?type=tcp#DE',
    'wireguard://key@de.example.com:51820#DE-WG',
    'openvpn://cHJvZmlsZQ',
    'l2tp://ali:l2tp-pass@nl.example.com?ipsec=1&psk=shared-key#NL',
  ],
  emails: ['ali', 'ali', 'ali', 'ali'],
  accounts: { ali: { limitIp: 2, userLimit: 3, password: 'ovpn-pass' } },
  tabs: ['v2ray', 'wireguard', 'openvpn', 'l2tp'],
  files: {
    wireguard: [
      {
        n: 1,
        name: 'Netherlands.conf',
        title: 'Netherlands',
        flag: '🇳🇱',
        body: '[Interface]\nPrivateKey = a',
      },
      {
        n: 2,
        name: 'Germany.conf',
        title: 'Germany',
        flag: '🇩🇪',
        body: '[Interface]\nPrivateKey = b',
      },
    ],
    openvpn: [{ n: 1, name: 'Netherlands.ovpn', title: 'Netherlands', flag: '🇳🇱' }],
    username: 'ali',
    password: 'ovpn-pass',
  },
  guide: {
    wireguard: {
      android: {
        en: [{ type: 'steps', items: ['Install WireGuard (Android)'] }],
        fa: [{ type: 'steps', items: ['WireGuard را نصب کنید (اندروید)'] }],
      },
      windows: {
        en: [{ type: 'heading', text: 'On Windows' }],
        fa: [{ type: 'heading', text: 'در ویندوز' }],
      },
    },
  },
};

function renderPage(overrides: Partial<Parameters<typeof SubPageView>[0]> = {}) {
  return renderWithProviders(
    <SubPageView data={data} userAgent={ANDROID} maxTouchPoints={5} {...overrides} />,
  );
}

let clicked: { href: string; download: string }[] = [];
beforeEach(() => {
  clicked = [];
  vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (
    this: HTMLAnchorElement,
  ) {
    clicked.push({ href: this.href, download: this.download });
  });
});
afterEach(() => {
  vi.restoreAllMocks();
  document.cookie = 'subLang=; expires=Thu, 01 Jan 1970 00:00:00 GMT; path=/';
});

describe('the subscription page', () => {
  it('has a tab for each kind of config the account holds and opens the one a link asks for', () => {
    renderPage({ requestedTab: 'wireguard' });
    const tabs = screen.getAllByRole('tab').filter((tab) => tab.id.startsWith('sub-tab-'));
    expect(tabs.map((tab) => tab.textContent)).toEqual(['V2Ray', 'WireGuard', 'OpenVPN', 'L2TP']);
    expect(screen.getByRole('tab', { name: 'WireGuard' }).getAttribute('aria-selected')).toBe(
      'true',
    );
  });

  // A file must arrive under its own name: the download goes to the server's file route, whose
  // name and type keep .conf a .conf.
  it('downloads each WireGuard file and all of them from the subscription server', () => {
    renderPage({ requestedTab: 'wireguard' });
    fireEvent.click(screen.getByRole('button', { name: /Download Germany\.conf/ }));
    fireEvent.click(screen.getByRole('button', { name: /Download all \(ZIP\)/ }));
    expect(clicked).toEqual([
      { href: `${SUB}/wireguard/2`, download: 'Germany.conf' },
      { href: `${SUB}/wireguard/all.zip`, download: 'wireguard.zip' },
    ]);
  });

  it("shows the guide for the visitor's platform and switches with the platform", () => {
    renderPage({ requestedTab: 'wireguard' });
    expect(screen.getByText('Install WireGuard (Android)')).toBeTruthy();
    fireEvent.click(screen.getByRole('tab', { name: 'Windows' }));
    expect(screen.getByRole('heading', { name: 'On Windows' })).toBeTruthy();
    expect(screen.queryByText('Install WireGuard (Android)')).toBeNull();
  });

  it('shows the Persian guide right to left on a Persian page', () => {
    document.cookie = 'subLang=fa-IR; path=/';
    renderPage({ requestedTab: 'wireguard' });
    const step = screen.getByText('WireGuard را نصب کنید (اندروید)');
    expect(step.closest('.sub-guide-blocks')?.getAttribute('dir')).toBe('rtl');
    expect(
      step.closest('.sub-guide-step')?.querySelector('.sub-guide-step-number')?.textContent,
    ).toBe('۱');
  });

  it('gives OpenVPN its login and L2TP each value to copy, with the users allowed at once', () => {
    renderPage({ requestedTab: 'openvpn' });
    const panel = screen.getByRole('tabpanel', { name: 'OpenVPN' });
    expect(within(panel).getByText('ovpn-pass')).toBeTruthy();
    expect(within(panel).getByText('3')).toBeTruthy();
    fireEvent.click(screen.getByRole('tab', { name: 'L2TP' }));
    for (const value of ['nl.example.com', 'ali', 'l2tp-pass', 'shared-key']) {
      expect(screen.getByText(value)).toBeTruthy();
    }
  });

  it('lists only the proxy links on the V2Ray tab, under the account and its IP limit', () => {
    renderPage({ requestedTab: 'v2ray' });
    fireEvent.click(screen.getByText('Servers (1)'));
    expect(screen.getByText('DE')).toBeTruthy();
    expect(screen.queryByText('DE-WG')).toBeNull();
    const account = screen.getByTestId('sub-account');
    expect(within(account).getByText('ali')).toBeTruthy();
    expect(within(account).getByText('2')).toBeTruthy();
  });

  it('asks Telegram to download inside the Mini App and goes back to the previous tab', () => {
    let back: () => void = () => {};
    const miniApp: MiniApp = {
      version: '8.0',
      platform: 'android',
      dark: null,
      download: vi.fn(),
      openLink: vi.fn(),
      setBackVisible: vi.fn(),
      onBack: (handler) => {
        back = handler;
        return () => {};
      },
    };
    renderPage({ miniApp, requestedTab: 'wireguard' });
    fireEvent.click(screen.getByRole('button', { name: /Download Netherlands\.conf/ }));
    expect(miniApp.download).toHaveBeenCalledWith(`${SUB}/wireguard/1`, 'Netherlands.conf');
    expect(clicked).toEqual([]);
    fireEvent.click(screen.getByRole('tab', { name: 'OpenVPN' }));
    expect(miniApp.setBackVisible).toHaveBeenLastCalledWith(true);
    act(() => back());
    expect(screen.getByRole('tab', { name: 'WireGuard' }).getAttribute('aria-selected')).toBe(
      'true',
    );
  });
});
