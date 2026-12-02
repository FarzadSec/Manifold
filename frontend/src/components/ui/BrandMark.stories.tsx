import type { Meta, StoryObj } from '@storybook/react-vite';

import BrandMark from './BrandMark';

const meta = {
  title: 'UI/BrandMark',
  component: BrandMark,
  tags: ['autodocs'],
  parameters: {
    docs: {
      description: {
        component:
          "Manifold's mark: three strands joining into one line. Draws in the brand accent and saffron from the page's --mf-* tokens, so it follows light and dark mode.",
      },
    },
  },
  argTypes: {
    size: { description: 'Width and height in pixels.' },
    className: { description: 'Extra class for placement.' },
  },
} satisfies Meta<typeof BrandMark>;

export default meta;

type Story = StoryObj<typeof meta>;

export const Default: Story = {};

export const Large: Story = {
  args: { size: 64 },
};
