import type { Meta, StoryObj } from '@storybook/react-vite';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { expect, within } from 'storybook/test';

import { keys } from '@/api/queryKeys';
import type { GuideBlock, GuideView } from '@/generated/types';
import { AllSetting } from '@/models/setting';
import defaults from '../../../../internal/subguide/defaults.json';
import SubscriptionGuideTab from './SubscriptionGuideTab';

const guide = defaults as Record<string, Record<string, Record<string, GuideBlock[]>>>;
const view: GuideView = {
  maxUploadMB: 100,
  media: [],
  sections: Object.entries(guide).flatMap(([tab, platforms]) =>
    Object.entries(platforms).flatMap(([platform, langs]) =>
      Object.entries(langs).map(([lang, blocks]) => ({
        tab,
        platform,
        lang,
        blocks,
        custom: false,
      })),
    ),
  ),
};

function seeded() {
  const client = new QueryClient({
    defaultOptions: { queries: { staleTime: Infinity, retry: false } },
  });
  client.setQueryData(keys.subGuide.view(), view);
  return client;
}

const meta = {
  title: 'Settings/Connection guide editor',
  component: SubscriptionGuideTab,
  tags: ['autodocs'],
  decorators: [
    (Story) => (
      <QueryClientProvider client={seeded()}>
        <Story />
      </QueryClientProvider>
    ),
  ],
  parameters: {
    docs: {
      description: {
        component:
          'The admin arranges the subscription page guide per tab, device and language: blocks are added, edited, moved and removed with a live phone-sized preview, saved per section or put back to the default. Uploads live in the media library below.',
      },
    },
  },
  argTypes: {
    allSetting: { description: 'The panel settings; subGuideMaxUploadMB is edited here.' },
    updateSetting: { description: 'Changes a setting, saved with the settings page.' },
  },
  args: { allSetting: new AllSetting(), updateSetting: () => undefined },
} satisfies Meta<typeof SubscriptionGuideTab>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {
  play: async ({ canvasElement }) => {
    const editor = within(canvasElement);
    await expect(await editor.findByTestId('guide-preview')).toHaveAttribute('dir', 'rtl');
  },
};
