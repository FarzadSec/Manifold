import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type ReactNode,
} from 'react';
import { useTranslation } from 'react-i18next';
import { Alert, Button, Card, ConfigProvider, Empty, Layout, message } from 'antd';
import {
  ApiOutlined,
  AppstoreOutlined,
  ChromeOutlined,
  ClockCircleOutlined,
  CustomerServiceOutlined,
  ExportOutlined,
  LockOutlined,
  RocketOutlined,
  ThunderboltOutlined,
} from '@ant-design/icons';

import { ClipboardManager, LanguageManager } from '@/utils';
import { setMessageInstance } from '@/utils/messageBus';
import { useTheme } from '@/hooks/useTheme';
import { modePalette } from '@/theme/brand';
import { languageDirection } from '@/i18n/direction';
import SubHeader from './SubHeader';
import SubHero from './SubHero';
import SubPills from './SubPills';
import SubLinkPanel from './SubLinkPanel';
import SubFilesPanel from './SubFilesPanel';
import SubL2tpPanel from './SubL2tpPanel';
import SubAppPanel from './SubAppPanel';
import SubAppButtons from './SubAppButtons';
import SubGuideSection from './SubGuideSection';
import { SubActionsContext, browserActions } from './subActions';
import { connectMiniApp, type MiniApp } from './telegram';
import {
  SUB_TABS,
  buildSubApps,
  daysUntil,
  defaultTab,
  detectGuidePlatform,
  resolveSubStatus,
  subFileUrl,
  type GuidePlatform,
  type SubTab,
} from './subPageModel';
import './SubPage.css';

const TAB_ICONS: Record<SubTab, ReactNode> = {
  v2ray: <RocketOutlined aria-hidden />,
  wireguard: <ThunderboltOutlined aria-hidden />,
  openvpn: <LockOutlined aria-hidden />,
  l2tp: <ApiOutlined aria-hidden />,
  app: <AppstoreOutlined aria-hidden />,
  browser: <ChromeOutlined aria-hidden />,
};

const NOT_PROXY_APP = /^(openvpn|l2tp|wireguard|wg|awg|vpn|browser):\/\//i;

export interface SubPageViewProps {
  data: SubPageData;
  userAgent?: string;
  maxTouchPoints?: number;
  miniApp?: MiniApp | null;
  /** The tab a link asked for (#wireguard). */
  requestedTab?: string;
}

export function SubPageView({
  data,
  userAgent = navigator.userAgent,
  maxTouchPoints = navigator.maxTouchPoints ?? 0,
  miniApp = null,
  requestedTab,
}: SubPageViewProps) {
  const { t } = useTranslation();
  const { isDark, isUltra, antdThemeConfig, toggleTheme } = useTheme();
  const [messageApi, messageContextHolder] = message.useMessage();
  useEffect(() => {
    setMessageInstance(messageApi);
  }, [messageApi]);
  const [lang, setLang] = useState<string>(() => LanguageManager.getLanguage('subscription'));
  const onLangChange = useCallback((next: string) => {
    setLang(next);
    LanguageManager.setLanguage(next, 'subscription');
  }, []);

  const followedTelegramTheme = useRef(false);
  useEffect(() => {
    if (followedTelegramTheme.current || !miniApp || miniApp.dark === null) return;
    followedTelegramTheme.current = true;
    if (miniApp.dark !== isDark) toggleTheme();
  }, [miniApp, isDark, toggleTheme]);

  const [loadedAt] = useState(() => Date.now());
  const view = useMemo(() => {
    const links: string[] = Array.isArray(data.links) ? data.links : [];
    const emails = [...new Set((data.emails ?? []).filter(Boolean))];
    const totalByte = Number(data.totalByte || 0);
    const usedByte =
      Number(data.usedByte || 0) || Number(data.downloadByte || 0) + Number(data.uploadByte || 0);
    const expireMs = Number(data.expire || 0) * 1000;
    const subUrl = data.subUrl || '';
    return {
      subUrl,
      sId: data.sId || '',
      subTitle: data.subTitle || '',
      links,
      proxyLinks: links.filter((l) => !NOT_PROXY_APP.test(l.trim())),
      l2tpLinks: links.filter((l) => /^l2tp:\/\//i.test(l.trim())),
      emails,
      username: emails[0] ?? '',
      tabs: (data.tabs ?? []).filter((tab): tab is SubTab => SUB_TABS.includes(tab as SubTab)),
      apps: buildSubApps({ subUrl, sId: data.sId || '', subTitle: data.subTitle || '' }),
      hero: {
        status: resolveSubStatus(
          { enabled: !!data.enabled, usedByte, totalByte, expireMs },
          loadedAt,
        ),
        daysLeft: daysUntil(expireMs, loadedAt),
        usedByte,
        totalByte,
        expireMs,
        lastOnlineMs: Number(data.lastOnline || 0),
        download: data.download || '0',
        upload: data.upload || '0',
        used: data.used || '0',
        total: data.total || '∞',
        remained: data.remained || '',
        datepicker: data.datepicker || 'gregorian',
      },
    };
  }, [data, loadedAt]);

  const [platform, setPlatform] = useState<GuidePlatform>(() =>
    detectGuidePlatform(userAgent, maxTouchPoints),
  );
  const [tab, setTab] = useState<SubTab | undefined>(() =>
    defaultTab(view.tabs, detectGuidePlatform(userAgent, maxTouchPoints), requestedTab),
  );
  const visited = useRef<SubTab[]>([]);
  const [canGoBack, setCanGoBack] = useState(false);

  const selectTab = useCallback(
    (next: SubTab) => {
      if (next === tab) return;
      if (tab) visited.current.push(tab);
      setCanGoBack(visited.current.length > 0);
      setTab(next);
      if (!miniApp) window.history.replaceState(null, '', `#${next}`);
    },
    [tab, miniApp],
  );

  useEffect(() => {
    miniApp?.setBackVisible(canGoBack);
  }, [miniApp, canGoBack]);
  useEffect(() => {
    if (!miniApp) return undefined;
    return miniApp.onBack(() => {
      const previous = visited.current.pop();
      if (previous) setTab(previous);
      setCanGoBack(visited.current.length > 0);
    });
  }, [miniApp]);

  const copy = useCallback(
    async (value: string, toast?: string) => {
      if (!value) return;
      const ok = await ClipboardManager.copyText(value);
      if (ok) messageApi.success(toast ?? t('copied'));
    },
    [t, messageApi],
  );
  const actions = useMemo(() => browserActions(copy, miniApp), [copy, miniApp]);

  const direction = languageDirection(lang);
  const guideLang = lang.startsWith('fa') ? 'fa' : 'en';
  const guideDir = guideLang === 'fa' ? 'rtl' : 'ltr';
  const mediaUrl = useCallback(
    (name: string) => subFileUrl(view.subUrl, `guide/${name}`),
    [view.subUrl],
  );
  const pageClass = ['subscription-page', isDark && 'is-dark', isUltra && 'is-ultra']
    .filter(Boolean)
    .join(' ');
  // What the page draws on the primary colour itself takes the text colour antd's primary buttons have.
  const pageStyle = { '--sub-on-primary': modePalette(isDark, isUltra).onPrimary } as CSSProperties;
  const account = view.username ? data.accounts?.[view.username] : undefined;
  const files = data.files ?? {};
  const updateHours = Number(data.subUpdates || 0);

  const panel = (current: SubTab): ReactNode => {
    switch (current) {
      case 'v2ray':
        return (
          <SubLinkPanel
            subUrl={view.subUrl}
            subJsonUrl={data.subJsonUrl || ''}
            subClashUrl={data.subClashUrl || ''}
            links={view.proxyLinks}
            username={view.username}
            account={account}
          />
        );
      case 'wireguard':
      case 'openvpn':
        return (
          <SubFilesPanel
            kind={current}
            subUrl={view.subUrl}
            files={files[current] ?? []}
            username={files.username || view.username}
            password={files.password}
            usersAtOnce={account?.userLimit}
          />
        );
      case 'l2tp':
        return (
          <SubL2tpPanel
            subUrl={view.subUrl}
            username={view.username}
            links={view.l2tpLinks}
            usersAtOnce={account?.userLimit}
          />
        );
      default:
        return <SubAppPanel kind={current} subUrl={view.subUrl} appSignIn={data.appSignIn || ''} />;
    }
  };

  return (
    <SubActionsContext.Provider value={actions}>
      <ConfigProvider theme={antdThemeConfig} direction={direction}>
        {messageContextHolder}
        <Layout className={pageClass} style={pageStyle} dir={direction}>
          <Layout.Content className="sub-content">
            <Card className="sub-card">
              <SubHeader
                title={view.subTitle}
                sId={view.sId}
                email={view.emails.join(', ')}
                lang={lang}
                onLangChange={onLangChange}
              />
              {miniApp && (
                <Alert
                  className="sub-announce"
                  type="info"
                  showIcon
                  title={t('subscription.telegramHint')}
                  action={
                    <Button
                      size="small"
                      icon={<ExportOutlined aria-hidden />}
                      onClick={() => miniApp.openLink(window.location.href.split('#')[0])}
                    >
                      {t('subscription.openInBrowser')}
                    </Button>
                  }
                />
              )}
              {data.announce && (
                <Alert type="info" showIcon title={data.announce} className="sub-announce" />
              )}
              <SubHero {...view.hero} lang={lang} />
              <section className="sub-connect" aria-labelledby="sub-connect-title">
                <h2 id="sub-connect-title" className="sub-section-title">
                  {t('subscription.chooseMethod')}
                </h2>
                {view.tabs.length === 0 && <Empty description={t('subscription.noConfigs')} />}
                {view.tabs.length > 1 && (
                  <SubPills<SubTab>
                    label={t('subscription.chooseMethod')}
                    idPrefix="sub-tab"
                    controls="sub-panel"
                    value={tab}
                    onChange={selectTab}
                    options={view.tabs.map((item) => ({
                      value: item,
                      label: t(`subscription.tabs.${item}`),
                      icon: TAB_ICONS[item],
                    }))}
                  />
                )}
                {tab && (
                  <div
                    id="sub-panel"
                    className="sub-panel"
                    role="tabpanel"
                    aria-labelledby={view.tabs.length > 1 ? `sub-tab-${tab}` : 'sub-connect-title'}
                  >
                    <p className="sub-tab-intro">{t(`subscription.intro.${tab}`)}</p>
                    {panel(tab)}
                    <SubGuideSection
                      id={`guide-${tab}`}
                      blocks={data.guide?.[tab]?.[platform]?.[guideLang] ?? []}
                      platform={platform}
                      onPlatformChange={setPlatform}
                      lang={guideLang}
                      dir={guideDir}
                      mediaUrl={mediaUrl}
                      quickActions={
                        tab === 'v2ray' && view.subUrl ? (
                          <SubAppButtons apps={view.apps[platform]} />
                        ) : undefined
                      }
                    />
                  </div>
                )}
              </section>
              {(updateHours > 0 || data.subSupportUrl) && (
                <footer className="sub-footer">
                  {updateHours > 0 && (
                    <span>
                      <ClockCircleOutlined aria-hidden />
                      {t('subscription.updateInterval', { hours: updateHours })}
                    </span>
                  )}
                  {data.subSupportUrl && (
                    <a
                      href={data.subSupportUrl}
                      target="_blank"
                      rel="noopener noreferrer"
                      onClick={(e) => {
                        e.preventDefault();
                        actions.openLink(data.subSupportUrl || '');
                      }}
                    >
                      <CustomerServiceOutlined aria-hidden />
                      {t('subscription.support')}
                    </a>
                  )}
                </footer>
              )}
            </Card>
          </Layout.Content>
        </Layout>
      </ConfigProvider>
    </SubActionsContext.Provider>
  );
}

export default function SubPage() {
  const miniApp = useMemo(() => connectMiniApp(window), []);
  const requested = miniApp ? undefined : window.location.hash.replace(/^#/, '');
  return (
    <SubPageView data={window.__SUB_PAGE_DATA__ || {}} miniApp={miniApp} requestedTab={requested} />
  );
}
