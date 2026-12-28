import { useCallback, useContext, useMemo, useState } from 'react';
import type { ComponentType, CSSProperties } from 'react';
import { useLocation, useNavigate } from 'react-router';
import { useTranslation } from 'react-i18next';
import { Badge, ConfigProvider, Drawer, Layout, Menu, Tooltip } from 'antd';
import type { MenuProps } from 'antd';
import {
  ApartmentOutlined,
  BellOutlined,
  BugOutlined,
  CloseOutlined,
  CloudServerOutlined,
  ReadOutlined,
  ClusterOutlined,
  CodeOutlined,
  DatabaseOutlined,
  DiscordOutlined,
  LineChartOutlined,
  LogoutOutlined,
  MailOutlined,
  MenuFoldOutlined,
  MenuOutlined,
  MenuUnfoldOutlined,
  MobileOutlined,
  MoonFilled,
  MoonOutlined,
  SafetyOutlined,
  SearchOutlined,
  SettingOutlined,
  SunOutlined,
  TagOutlined,
  TelegramFilled,
  UserOutlined,
} from '@ant-design/icons';

import { HttpUtil } from '@/utils';
import { isTunnelEdition } from '@/utils/edition';
import { formatPanelVersion } from '@/lib/panel-version';
import { pauseAnimationsUntilLeave, useTheme } from '@/hooks/useTheme';
import { useAllSettings } from '@/api/queries/useAllSettings';
import { useCommandPalette } from '@/components/command-palette/useCommandPalette';
import { ROUTE_SECTIONS, navigableRoutes, type RouteSection } from '@/routes/panelRoutes';
import { useAccess } from '@/api/queries/useAccess';
import { useUnseenAppReports } from '@/api/queries/useAppReports';
import BrandMark from '@/components/ui/BrandMark';
import AccountModal from './AccountModal';
import './AppSidebar.css';

// The palette listens for Ctrl as well as Cmd, so the chip must not show a
// Mac glyph to the Linux and Windows operators who are most of this panel's.
const SHORTCUT_MODIFIER = /Mac|iPhone|iPad|iPod/.test(navigator.userAgent) ? '⌘' : 'Ctrl';
const LOGOUT_KEY = '__logout__';
const ACCOUNT_KEY = '__account__';
const RAIL_WIDTH = 72;
const SIDER_WIDTH = 240;
const SIDEBAR_COLLAPSED_KEY = 'sidebar-collapsed';

// The side the sidebar faces into the page: right of it left to right, left of it right to left.
function usePageSide(): { toPage: 'left' | 'right'; sidebarEdge: 'left' | 'right' } {
  const rtl = useContext(ConfigProvider.ConfigContext).direction === 'rtl';
  return rtl ? { toPage: 'left', sidebarEdge: 'right' } : { toPage: 'right', sidebarEdge: 'left' };
}

function VersionBadge({ version, collapsed }: { version: string; collapsed?: boolean }) {
  const { t } = useTranslation();
  const relay = isTunnelEdition();
  const edition = t(relay ? 'menu.editionRelay' : 'menu.editionFull');
  const label = version ? formatPanelVersion(version) : '';
  return (
    <span className="sider-version" title={label ? `${edition} ${label}` : edition}>
      {collapsed ? (
        <TagOutlined aria-label={label ? `${edition} ${label}` : edition} />
      ) : (
        <>
          <span className={`sider-edition${relay ? ' is-relay' : ''}`}>{edition}</span>
          {label && <span className="sider-version-text">{label}</span>}
        </>
      )}
    </span>
  );
}

function AccountCard({
  collapsed,
  onOpenAccount,
  onLogout,
}: {
  collapsed?: boolean;
  onOpenAccount: () => void;
  onLogout: () => void;
}) {
  const { t } = useTranslation();
  const { me } = useAccess();
  const name = me?.username ?? '';
  const role = me?.isOwner
    ? t('pages.access.owner')
    : t(`pages.access.tier.${me?.tier ?? 'admin'}`);
  const accountLabel = t('pages.access.myAccount');
  const { toPage } = usePageSide();
  const avatar = (
    <span className="sider-avatar" aria-hidden>
      {name ? name.slice(0, 1).toUpperCase() : <UserOutlined aria-hidden />}
    </span>
  );
  return (
    <div className={`sider-account${collapsed ? ' is-rail' : ''}`}>
      <Tooltip title={collapsed ? accountLabel : undefined} placement={toPage}>
        <button
          type="button"
          className="sider-account-main"
          aria-label={accountLabel}
          onClick={onOpenAccount}
        >
          {avatar}
          {!collapsed && (
            <span className="sider-account-text">
              <span className="sider-account-name">{name || accountLabel}</span>
              <span className="sider-account-role">{role}</span>
            </span>
          )}
        </button>
      </Tooltip>
      <Tooltip title={t('logout')} placement={collapsed ? toPage : 'top'}>
        <button type="button" className="sider-logout" aria-label={t('logout')} onClick={onLogout}>
          <LogoutOutlined aria-hidden />
        </button>
      </Tooltip>
    </div>
  );
}

function ThemeCycleButton({
  id,
  isDark,
  isUltra,
  onCycle,
  ariaLabel,
}: {
  id: string;
  isDark: boolean;
  isUltra: boolean;
  onCycle: () => void;
  ariaLabel: string;
}) {
  const icon = !isDark ? (
    <SunOutlined aria-hidden />
  ) : !isUltra ? (
    <MoonOutlined aria-hidden />
  ) : (
    <MoonFilled aria-hidden />
  );
  return (
    <button
      id={id}
      type="button"
      className="sidebar-theme-cycle"
      aria-label={ariaLabel}
      title={ariaLabel}
      onClick={onCycle}
    >
      {icon}
    </button>
  );
}

function readSidebarCollapsed() {
  try {
    return localStorage.getItem(SIDEBAR_COLLAPSED_KEY) === 'true';
  } catch {
    return false;
  }
}

function saveSidebarCollapsed(collapsed: boolean) {
  try {
    localStorage.setItem(SIDEBAR_COLLAPSED_KEY, String(collapsed));
  } catch {}
}

export default function AppSidebar() {
  const { t } = useTranslation();
  const productName = isTunnelEdition() ? 'Manifold Relay' : 'Manifold';
  const { isDark, isUltra, toggleTheme, toggleUltra } = useTheme();
  const { open: openCommandPalette } = useCommandPalette();
  const { toPage, sidebarEdge } = usePageSide();
  const navigate = useNavigate();
  const { pathname, hash } = useLocation();
  const access = useAccess();
  const { allSetting } = useAllSettings(access.can('settings:read'));
  const showSubFormats = !!(allSetting.subJsonEnable || allSetting.subClashEnable);
  const showSubBalancers = !!allSetting.subJsonEnable;
  const unseenReports = useUnseenAppReports(access.can('settings:read') && !access.isReseller);

  const [railCollapsed, setRailCollapsed] = useState(readSidebarCollapsed);
  const [drawerOpen, setDrawerOpen] = useState(false);
  const railStyle = useMemo(
    () => ({ '--sider-rail': `${railCollapsed ? RAIL_WIDTH : SIDER_WIDTH}px` }) as CSSProperties,
    [railCollapsed],
  );

  const toggleCollapsed = useCallback(() => {
    const next = !railCollapsed;
    saveSidebarCollapsed(next);
    setRailCollapsed(next);
  }, [railCollapsed]);

  const currentTheme: 'light' | 'dark' = isDark ? 'dark' : 'light';
  const panelVersion = window.X_UI_CUR_VER || '';

  const navItems = useMemo<
    { key: string; icon: ComponentType; title: string; section?: RouteSection }[]
  >(
    () =>
      navigableRoutes(access).map((route) => ({
        key: route.path,
        icon: route.icon,
        title: t(route.titleKey),
        section: route.section,
      })),
    [t, access],
  );
  const [accountOpen, setAccountOpen] = useState(false);

  const settingsChildren = useMemo<NonNullable<MenuProps['items']>>(() => {
    const children: NonNullable<MenuProps['items']> = [
      {
        key: '/settings#general',
        icon: <SettingOutlined aria-hidden />,
        label: t('pages.settings.panelSettings'),
      },
      {
        key: '/settings#security',
        icon: <SafetyOutlined aria-hidden />,
        label: t('pages.settings.securitySettings'),
      },
      {
        key: '/settings#telegram',
        icon: <TelegramFilled aria-hidden />,
        label: t('pages.settings.TGBotSettings'),
      },
      {
        key: '/settings#email',
        icon: <MailOutlined aria-hidden />,
        label: t('pages.settings.emailSettings'),
      },
      {
        key: '/settings#discord',
        icon: <DiscordOutlined aria-hidden />,
        label: t('pages.settings.discordSettings'),
      },
      {
        key: '/settings#subscription',
        icon: <CloudServerOutlined aria-hidden />,
        label: t('pages.settings.subSettings'),
      },
    ];
    if (showSubFormats) {
      children.push({
        key: '/settings#subscription-formats',
        icon: <CodeOutlined aria-hidden />,
        label: t('menu.subFormats'),
      });
    }
    if (showSubBalancers) {
      children.push({
        key: '/settings#subscription-balancers',
        icon: <ApartmentOutlined aria-hidden />,
        label: t('pages.settings.subBalancers.menu'),
      });
    }
    children.push({
      key: '/settings#subscription-guide',
      icon: <ReadOutlined aria-hidden />,
      label: t('pages.settings.guide.menu'),
    });
    children.push({
      key: '/settings#subscription-app',
      icon: <MobileOutlined aria-hidden />,
      label: t('pages.settings.app.menu'),
    });
    children.push({
      key: '/settings#app-notices',
      icon: <BellOutlined aria-hidden />,
      label: t('pages.settings.app.notices.menu'),
    });
    children.push({
      key: '/settings#app-reports',
      icon: <BugOutlined aria-hidden />,
      label: (
        <span className="menu-label-with-badge">
          {t('pages.settings.app.reports.menu')}
          <Badge count={unseenReports} size="small" overflowCount={99} />
        </span>
      ),
    });
    children.push({
      key: '/settings#app-stats',
      icon: <LineChartOutlined aria-hidden />,
      label: t('pages.settings.app.stats.menu'),
    });
    return children;
  }, [t, showSubFormats, showSubBalancers, unseenReports]);

  const xrayChildren = useMemo<NonNullable<MenuProps['items']>>(
    () => [
      {
        key: '/xray#basic',
        icon: <SettingOutlined aria-hidden />,
        label: t('pages.xray.basicTemplate'),
      },
      {
        key: '/xray#balancer',
        icon: <ClusterOutlined aria-hidden />,
        label: t('pages.xray.Balancers'),
      },
      { key: '/xray#dns', icon: <DatabaseOutlined aria-hidden />, label: 'DNS' },
      {
        key: '/xray#advanced',
        icon: <CodeOutlined aria-hidden />,
        label: t('pages.xray.advancedTemplate'),
      },
    ],
    [t],
  );

  const settingsActive = pathname === '/settings';
  const xrayActive = pathname === '/xray';
  const selectedKey = settingsActive
    ? `/settings${hash || '#general'}`
    : xrayActive
      ? `/xray${hash || '#basic'}`
      : pathname === ''
        ? '/'
        : pathname;

  const openSubmenu = settingsActive ? '/settings' : xrayActive ? '/xray' : null;
  const [openKeys, setOpenKeys] = useState<string[]>(() => (openSubmenu ? [openSubmenu] : []));
  if (openSubmenu && !openKeys.includes(openSubmenu)) {
    setOpenKeys([...openKeys, openSubmenu]);
  }

  const toMenuItems = useCallback(
    (items: typeof navItems): MenuProps['items'] =>
      items.map((tab) => {
        const Icon = tab.icon;
        if (tab.key === '/settings') {
          return {
            key: tab.key,
            icon: <Icon aria-hidden />,
            label: tab.title,
            children: settingsChildren,
          };
        }
        if (tab.key === '/xray') {
          return {
            key: tab.key,
            icon: <Icon aria-hidden />,
            label: tab.title,
            children: xrayChildren,
          };
        }
        return { key: tab.key, icon: <Icon aria-hidden />, label: tab.title, title: '' };
      }),
    [settingsChildren, xrayChildren],
  );

  // In the full sidebar each section gets a heading; the narrow rail separates them with a line.
  const sectionedItems = useCallback(
    (items: typeof navItems, rail: boolean): MenuProps['items'] => {
      const out: NonNullable<MenuProps['items']> = [];
      for (const section of ROUTE_SECTIONS) {
        const inSection = items.filter((tab) => (tab.section ?? 'home') === section);
        if (inSection.length === 0) continue;
        const children = toMenuItems(inSection) ?? [];
        if (section === 'home') {
          out.push(...children);
        } else if (rail) {
          out.push({ type: 'divider', key: `div-${section}` }, ...children);
        } else {
          out.push({
            type: 'group',
            key: `sec-${section}`,
            label: t(`menu.section.${section}`),
            children,
          });
        }
      }
      return out;
    },
    [toMenuItems, t],
  );

  const openLink = useCallback(
    async (key: string) => {
      if (key === ACCOUNT_KEY) {
        setAccountOpen(true);
        return;
      }
      if (key === LOGOUT_KEY) {
        await HttpUtil.post('/logout');
        window.location.href = window.X_UI_BASE_PATH || '/';
        return;
      }
      navigate(key);
    },
    [navigate],
  );

  const onMenuClick = useCallback<NonNullable<MenuProps['onClick']>>(
    ({ key }) => {
      openLink(String(key));
    },
    [openLink],
  );

  const cycleTheme = useCallback(
    (id: string) => {
      pauseAnimationsUntilLeave(id);
      if (!isDark) {
        toggleTheme();
        if (isUltra) toggleUltra();
      } else if (!isUltra) {
        toggleUltra();
      } else {
        toggleUltra();
        toggleTheme();
      }
    },
    [isDark, isUltra, toggleTheme, toggleUltra],
  );

  const commandLabel = t('commandPalette.title') || 'Command Palette (Ctrl + K)';
  const commandKbd = (
    <span className="sidebar-command-kbd" dir="ltr">
      <span className="kbd-cmd">{SHORTCUT_MODIFIER}</span>
      <span className="kbd-key">K</span>
    </span>
  );

  return (
    <div className={`ant-sidebar${railCollapsed ? ' is-rail' : ''}`} style={railStyle}>
      <Layout.Sider
        theme={currentTheme}
        width={SIDER_WIDTH}
        collapsedWidth={RAIL_WIDTH}
        collapsed={railCollapsed}
      >
        <div className="sider-brand">
          <div className="brand-block">
            <BrandMark size={30} />
            {!railCollapsed && <span className="brand-text">{productName}</span>}
          </div>
          <div className="brand-actions">
            {!railCollapsed && (
              <ThemeCycleButton
                id="theme-cycle"
                isDark={isDark}
                isUltra={isUltra}
                onCycle={() => cycleTheme('theme-cycle')}
                ariaLabel={t('menu.theme')}
              />
            )}
            <button
              type="button"
              className="sidebar-collapse"
              aria-label={t(railCollapsed ? 'menu.expandSidebar' : 'menu.collapseSidebar')}
              aria-expanded={!railCollapsed}
              title={t(railCollapsed ? 'menu.expandSidebar' : 'menu.collapseSidebar')}
              onClick={toggleCollapsed}
            >
              {railCollapsed ? (
                <MenuUnfoldOutlined aria-hidden />
              ) : (
                <MenuFoldOutlined aria-hidden />
              )}
            </button>
          </div>
        </div>
        <Tooltip title={railCollapsed ? commandLabel : undefined} placement={toPage}>
          <button
            type="button"
            className={`sidebar-command-trigger${railCollapsed ? ' collapsed' : ''}`}
            onClick={openCommandPalette}
            aria-label={commandLabel}
          >
            <span className="sidebar-command-left">
              <SearchOutlined aria-hidden className="sidebar-command-icon" />
              <span className="sidebar-command-text">
                {t('commandPalette.search') || 'Search...'}
              </span>
            </span>
            {commandKbd}
          </button>
        </Tooltip>
        <Menu
          theme={currentTheme}
          mode="inline"
          selectedKeys={[selectedKey]}
          openKeys={railCollapsed ? undefined : openKeys}
          onOpenChange={(keys) => setOpenKeys(keys as string[])}
          className="sider-nav"
          items={sectionedItems(navItems, railCollapsed)}
          onClick={onMenuClick}
        />
        <div className="sider-footer">
          <AccountCard
            collapsed={railCollapsed}
            onOpenAccount={() => void openLink(ACCOUNT_KEY)}
            onLogout={() => void openLink(LOGOUT_KEY)}
          />
          <VersionBadge version={panelVersion} collapsed={railCollapsed} />
        </div>
      </Layout.Sider>

      <Drawer
        placement={sidebarEdge}
        closable={false}
        open={drawerOpen}
        rootClassName={`${currentTheme} sider-drawer`}
        size="min(82vw, 320px)"
        styles={{
          wrapper: { padding: 0 },
          body: { padding: 0, display: 'flex', flexDirection: 'column', height: '100%' },
          header: { display: 'none' },
        }}
        onClose={() => setDrawerOpen(false)}
      >
        <div className="drawer-header">
          <div className="brand-block">
            <BrandMark size={30} />
            <span className="drawer-brand">{productName}</span>
          </div>
          <div className="drawer-header-actions">
            <ThemeCycleButton
              id="theme-cycle-drawer"
              isDark={isDark}
              isUltra={isUltra}
              onCycle={() => cycleTheme('theme-cycle-drawer')}
              ariaLabel={t('menu.theme')}
            />
            <button
              className="drawer-close"
              type="button"
              aria-label={t('close')}
              onClick={() => setDrawerOpen(false)}
            >
              <CloseOutlined aria-hidden />
            </button>
          </div>
        </div>
        <button
          type="button"
          className="sidebar-command-trigger"
          onClick={() => {
            setDrawerOpen(false);
            openCommandPalette();
          }}
          aria-label={commandLabel}
        >
          <span className="sidebar-command-left">
            <SearchOutlined aria-hidden className="sidebar-command-icon" />
            <span className="sidebar-command-text">
              {t('commandPalette.search') || 'Search...'}
            </span>
          </span>
          {commandKbd}
        </button>
        <Menu
          theme={currentTheme}
          mode="inline"
          selectedKeys={[selectedKey]}
          openKeys={openKeys}
          onOpenChange={(keys) => setOpenKeys(keys as string[])}
          className="drawer-menu drawer-nav"
          items={sectionedItems(navItems, false)}
          onClick={(info) => {
            onMenuClick(info);
            setDrawerOpen(false);
          }}
        />
        <div className="drawer-footer">
          <AccountCard
            onOpenAccount={() => {
              setDrawerOpen(false);
              void openLink(ACCOUNT_KEY);
            }}
            onLogout={() => void openLink(LOGOUT_KEY)}
          />
          <VersionBadge version={panelVersion} />
        </div>
      </Drawer>

      <AccountModal open={accountOpen} onClose={() => setAccountOpen(false)} />

      {!drawerOpen && (
        <button
          className="drawer-handle"
          type="button"
          aria-label={t('menu.openMenu')}
          onClick={() => setDrawerOpen(true)}
        >
          <MenuOutlined aria-hidden />
        </button>
      )}
    </div>
  );
}
