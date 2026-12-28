import { useTranslation } from 'react-i18next';
import { Collapse } from 'antd';

import { APP_ICONS } from './appIcons';
import type { SubApp } from './subPageModel';

function AppIcon({ name }: { name: string }) {
  const icon = APP_ICONS[name];
  if (!icon) {
    return (
      <span className="sub-app-mark" aria-hidden="true">
        {name.charAt(0)}
      </span>
    );
  }
  if (icon.tinted) {
    const mask = `url("${icon.src}")`;
    return (
      <span className="sub-app-mark" aria-hidden="true">
        <span className="sub-app-glyph" style={{ maskImage: mask, WebkitMaskImage: mask }} />
      </span>
    );
  }
  return <img className="sub-app-logo" src={icon.src} alt="" width={32} height={32} />;
}

function AppLinks({ apps }: { apps: SubApp[] }) {
  const { t } = useTranslation();
  return (
    <div className="sub-app-grid">
      {apps.map((app) => (
        <a key={app.name} className="sub-app-link" href={app.url}>
          <AppIcon name={app.name} />
          <span className="sub-app-name">{t('subscription.addToApp', { app: app.name })}</span>
          <span className="sub-app-add" aria-hidden="true">
            {t('add')}
          </span>
        </a>
      ))}
    </div>
  );
}

// One-tap imports open their app with the link filled in; the guide's own apps come first, the rest wait
// behind one tap so they do not push the steps off the screen.
export default function SubAppButtons({ apps, shown = 2 }: { apps: SubApp[]; shown?: number }) {
  const { t } = useTranslation();
  const more = apps.slice(shown);
  return (
    <div className="sub-quick">
      <div className="sub-quick-title">{t('subscription.oneTap')}</div>
      <AppLinks apps={apps.slice(0, shown)} />
      {more.length > 0 && (
        <Collapse
          size="small"
          ghost
          items={[
            {
              key: 'more',
              label: t('subscription.moreApps', { count: more.length }),
              children: <AppLinks apps={more} />,
            },
          ]}
        />
      )}
    </div>
  );
}
