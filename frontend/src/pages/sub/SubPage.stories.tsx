import type { Meta, StoryObj } from '@storybook/react-vite';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { expect, within } from 'storybook/test';

import { ThemeProvider } from '@/hooks/useTheme';
import defaults from '../../../../internal/subguide/defaults.json';
import { SubPageView } from './SubPage';
import type { MiniApp } from './telegram';

const SUB = 'https://sub.example.com:2096/sub/k3x9q2m7';
const ANDROID =
  'Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 Chrome/131.0 Mobile Safari/537.36';
const WINDOWS =
  'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/131.0 Safari/537.36';

const sample: SubPageData = {
  sId: 'k3x9q2m7',
  enabled: true,
  subUrl: SUB,
  subTitle: 'Example VPN',
  total: '∞',
  links: [
    'vless://11111111-2222-4333-8444-555555555555@de.example.com:443?type=tcp&security=reality#Germany',
    'wireguard://cHJpdmF0ZQ@de.example.com:51820#Germany-WG',
    'openvpn://cHJvZmlsZQ',
    'l2tp://dana:l2tp-pass@nl.example.com?ipsec=1&psk=shared-key#Netherlands',
  ],
  emails: ['dana', 'dana', 'dana', 'dana'],
  accounts: { dana: { limitIp: 2, userLimit: 1, password: 'ovpn-pass' } },
  tabs: ['v2ray', 'wireguard', 'openvpn', 'l2tp', 'app', 'browser'],
  appSignIn: `dtconnect://login?sub=${encodeURIComponent(SUB)}&user=dana`,
  files: {
    wireguard: [
      {
        n: 1,
        name: 'Netherlands.conf',
        title: 'Netherlands',
        flag: '🇳🇱',
        body: '[Interface]\nPrivateKey = x',
      },
      {
        n: 2,
        name: 'Germany.conf',
        title: 'Germany',
        flag: '🇩🇪',
        city: 'Frankfurt',
        body: '[Interface]\nPrivateKey = y',
      },
    ],
    openvpn: [
      { n: 1, name: 'Netherlands.ovpn', title: 'Netherlands', flag: '🇳🇱' },
      { n: 2, name: 'Germany.ovpn', title: 'Germany', flag: '🇩🇪', city: 'Frankfurt' },
    ],
    username: 'dana',
    password: 'ovpn-pass',
  },
  guide: defaults,
};

const telegram: MiniApp = {
  version: '8.0',
  platform: 'android',
  dark: true,
  download: () => undefined,
  openLink: () => undefined,
  setBackVisible: () => undefined,
  onBack: () => () => undefined,
};

const meta = {
  title: 'Subscription/Subscription page',
  component: SubPageView,
  tags: ['autodocs'],
  decorators: [
    (Story) => (
      <QueryClientProvider client={new QueryClient()}>
        <ThemeProvider>
          <Story />
        </ThemeProvider>
      </QueryClientProvider>
    ),
  ],
  parameters: {
    layout: 'fullscreen',
    docs: {
      description: {
        component:
          'The page a customer sees at their subscription link: one tab per kind of config the account holds, each with its configs, a download-all and the connection guide for the detected platform. `data` is what the server injects as window.__SUB_PAGE_DATA__; `miniApp` is set inside Telegram.',
      },
    },
  },
  argTypes: {
    data: { description: 'The page data the subscription server injects.' },
    requestedTab: { description: 'The tab a #fragment in the link asks for.' },
    miniApp: { description: 'The Telegram Mini App bridge, or null in a browser.' },
  },
  args: { data: sample, userAgent: ANDROID, maxTouchPoints: 5 },
} satisfies Meta<typeof SubPageView>;

export default meta;
type Story = StoryObj<typeof meta>;

export const OnAPhone: Story = {
  play: async ({ canvasElement }) => {
    const page = within(canvasElement);
    await expect(page.getByRole('tab', { name: 'DT Connect' })).toHaveAttribute(
      'aria-selected',
      'true',
    );
  },
};

export const WireGuardOnWindows: Story = {
  args: { requestedTab: 'wireguard', userAgent: WINDOWS, maxTouchPoints: 0 },
  play: async ({ canvasElement }) => {
    const page = within(canvasElement);
    await expect(page.getByRole('tab', { name: 'Windows' })).toHaveAttribute(
      'aria-selected',
      'true',
    );
    await expect(page.getByRole('button', { name: /Download all \(ZIP\)/ })).toBeInTheDocument();
  },
};

export const InsideTelegram: Story = {
  args: { miniApp: telegram, requestedTab: 'openvpn' },
};
