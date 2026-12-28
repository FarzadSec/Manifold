import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import {
  AndroidFilled,
  AppleFilled,
  DesktopOutlined,
  LaptopOutlined,
  ReadOutlined,
  WindowsFilled,
} from '@ant-design/icons';

import type { GuideBlock } from '@/generated/types';
import SubGuideBlocks from './SubGuideBlocks';
import SubPills from './SubPills';
import { GUIDE_PLATFORMS, type GuidePlatform } from './subPageModel';

export const PLATFORM_ICONS: Record<GuidePlatform, ReactNode> = {
  android: <AndroidFilled aria-hidden />,
  ios: <AppleFilled aria-hidden />,
  windows: <WindowsFilled aria-hidden />,
  macos: <LaptopOutlined aria-hidden />,
  linux: <DesktopOutlined aria-hidden />,
};

interface SubGuideSectionProps {
  id: string;
  blocks: GuideBlock[];
  platform: GuidePlatform;
  onPlatformChange: (platform: GuidePlatform) => void;
  lang: 'fa' | 'en';
  dir: 'rtl' | 'ltr';
  mediaUrl: (name: string) => string;
  /** What the page itself offers on this platform before the admin's blocks, like one-tap imports. */
  quickActions?: ReactNode;
}

export default function SubGuideSection({
  id,
  blocks,
  platform,
  onPlatformChange,
  lang,
  dir,
  mediaUrl,
  quickActions,
}: SubGuideSectionProps) {
  const { t } = useTranslation();
  return (
    <section className="sub-guide" aria-labelledby={`${id}-title`}>
      <h2 id={`${id}-title`} className="sub-guide-title">
        <ReadOutlined aria-hidden /> {t('subscription.guide')}
      </h2>
      <p className="sub-muted">{t('subscription.guidePlatform')}</p>
      <SubPills<GuidePlatform>
        label={t('subscription.guidePlatform')}
        idPrefix={`${id}-platform`}
        controls={`${id}-body`}
        size="small"
        value={platform}
        onChange={onPlatformChange}
        options={GUIDE_PLATFORMS.map((p) => ({
          value: p,
          label: t(`subscription.platforms.${p}`),
          icon: PLATFORM_ICONS[p],
        }))}
      />
      <div id={`${id}-body`} role="tabpanel" aria-labelledby={`${id}-platform-${platform}`}>
        {quickActions}
        <SubGuideBlocks blocks={blocks} dir={dir} lang={lang} mediaUrl={mediaUrl} />
      </div>
    </section>
  );
}
