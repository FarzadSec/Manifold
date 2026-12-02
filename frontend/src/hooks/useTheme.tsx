import { createContext, useCallback, useContext, useLayoutEffect, useMemo, useState } from 'react';
import type { ReactNode } from 'react';
import { theme as antdTheme } from 'antd';
import type { ThemeConfig } from 'antd';

import { FONT_FAMILY, FONT_FAMILY_CODE, modePalette } from '@/theme/brand';
import type { ModePalette } from '@/theme/brand';

const STORAGE_DARK = 'dark-mode';
const STORAGE_ULTRA = 'isUltraDarkThemeEnabled';

function readBool(key: string, fallback: boolean): boolean {
  const raw = localStorage.getItem(key);
  if (raw === null) return fallback;
  return raw === 'true';
}

function applyDom(isDark: boolean, isUltra: boolean) {
  document.body.classList.remove('dark', 'light');
  document.body.classList.add(isDark ? 'dark' : 'light');
  // Native scrollbars read color-scheme, not the body class.
  document.documentElement.style.colorScheme = isDark ? 'dark' : 'light';
  if (isUltra) {
    document.documentElement.setAttribute('data-theme', 'ultra-dark');
  } else {
    document.documentElement.removeAttribute('data-theme');
  }
  const msg = document.getElementById('message');
  if (msg) {
    msg.classList.remove('dark', 'light');
    msg.classList.add(isDark ? 'dark' : 'light');
  }
}

// module load so the document is in the right theme before React mounts.
const initialDark = readBool(STORAGE_DARK, true);
const initialUltra = readBool(STORAGE_ULTRA, false);
applyDom(initialDark, initialUltra);

// hashed:false drops the `:where(.css-<hash>)` wrapper antd puts around every
// rule. It costs nothing in specificity — `:where()` contributes zero, so the
// panel's own `.ant-*` overrides still win — and it removes roughly 5,700
// wrappers, 16% of the generated stylesheet, from what the browser has to parse.
//
// cssVar.key pins the CSS-variable scope. Every panel page mounts its own
// ConfigProvider (there is no root one), and without a fixed key each mints a
// fresh useId-derived scope, so navigating re-serialises and re-injects the whole
// token block under a new class instead of reusing the one already in the head.
const SHARED_STYLE_CONFIG = {
  hashed: false,
  cssVar: { key: 'xui' },
} as const;

export function buildAntdThemeConfig(isDark: boolean, isUltra: boolean): ThemeConfig {
  const p = modePalette(isDark, isUltra);
  return {
    ...SHARED_STYLE_CONFIG,
    algorithm: isDark ? antdTheme.darkAlgorithm : antdTheme.defaultAlgorithm,
    token: {
      colorPrimary: p.primary,
      colorInfo: p.info,
      colorSuccess: p.success,
      colorWarning: p.warning,
      colorError: p.error,
      colorLink: p.primary,
      colorLinkHover: p.primaryHover,
      colorLinkActive: p.primaryActive,
      colorBgBase: p.bgLayout,
      colorBgLayout: p.bgLayout,
      colorBgContainer: p.bgContainer,
      colorBgElevated: p.bgElevated,
      colorBorder: p.border,
      colorBorderSecondary: p.borderSecondary,
      colorText: p.text,
      colorTextSecondary: p.textSecondary,
      colorTextTertiary: p.textTertiary,
      colorTextDescription: p.textTertiary,
      colorTextPlaceholder: p.textTertiary,
      fontFamily: FONT_FAMILY,
      fontFamilyCode: FONT_FAMILY_CODE,
      fontSize: 14,
      borderRadius: 8,
      borderRadiusSM: 6,
      borderRadiusLG: 14,
      borderRadiusXS: 4,
      controlHeight: 34,
      wireframe: false,
      boxShadow: isDark
        ? '0 10px 30px -12px rgba(0, 0, 0, 0.7), 0 2px 6px rgba(0, 0, 0, 0.35)'
        : '0 10px 30px -14px rgba(14, 27, 46, 0.28), 0 2px 6px rgba(14, 27, 46, 0.06)',
      boxShadowSecondary: isDark
        ? '0 16px 40px -16px rgba(0, 0, 0, 0.8), 0 3px 10px rgba(0, 0, 0, 0.4)'
        : '0 16px 40px -18px rgba(14, 27, 46, 0.32), 0 3px 10px rgba(14, 27, 46, 0.08)',
      motionDurationMid: '0.18s',
      motionDurationSlow: '0.26s',
      motionEaseInOut: 'cubic-bezier(0.32, 0.72, 0, 1)',
      motionEaseOut: 'cubic-bezier(0.22, 1, 0.36, 1)',
    },
    components: {
      Layout: {
        bodyBg: p.bgLayout,
        headerBg: p.bgSider,
        headerColor: p.text,
        footerBg: p.bgLayout,
        siderBg: p.bgSider,
        lightSiderBg: p.bgSider,
        triggerBg: p.bgContainer,
        triggerColor: p.text,
      },
      Menu: {
        itemBg: 'transparent',
        subMenuItemBg: 'transparent',
        darkItemBg: 'transparent',
        darkSubMenuItemBg: 'transparent',
        darkPopupBg: p.bgElevated,
        popupBg: p.bgElevated,
        itemHeight: 38,
        itemMarginInline: 10,
        itemBorderRadius: 10,
        iconSize: 16,
        collapsedIconSize: 17,
        darkItemColor: p.textSecondary,
        itemColor: p.textSecondary,
        darkItemSelectedBg: 'transparent',
        itemSelectedBg: 'transparent',
        darkItemSelectedColor: p.primary,
        itemSelectedColor: p.primary,
        groupTitleColor: p.textTertiary,
      },
      Card: {
        colorBorderSecondary: p.borderSecondary,
        headerFontSize: 15,
        headerFontSizeSM: 14,
      },
      Button: {
        primaryColor: p.onPrimary,
        fontWeight: 500,
        primaryShadow: 'none',
        defaultShadow: 'none',
        dangerShadow: 'none',
      },
      Table: {
        headerBg: isDark ? p.bgElevated : '#f5f7fb',
        headerColor: p.textSecondary,
        headerSplitColor: 'transparent',
        rowHoverBg: isDark ? 'rgba(47, 199, 184, 0.06)' : 'rgba(11, 122, 115, 0.045)',
        borderColor: p.borderSecondary,
        headerBorderRadius: 10,
      },
      Tabs: { itemSelectedColor: p.primary, inkBarColor: p.primary },
      Tag: { defaultBg: isDark ? p.bgElevated : '#f2f5f9' },
      Modal: { contentBg: p.bgContainer, headerBg: p.bgContainer, titleFontSize: 17 },
      Statistic: { contentFontSize: 22, titleFontSize: 12.5 },
      Segmented: {
        itemSelectedBg: p.bgContainer,
        trackBg: isDark ? p.bgSider : '#e5eaf2',
      },
      Tooltip: { colorBgSpotlight: isDark ? '#24324d' : '#14233b' },
    },
  };
}

export function pauseAnimationsUntilLeave(elementId: string): void {
  document.documentElement.setAttribute('data-theme-animations', 'off');
  const el = document.getElementById(elementId);
  if (!el) return;
  const restore = () => {
    document.documentElement.removeAttribute('data-theme-animations');
    el.removeEventListener('mouseleave', restore);
    el.removeEventListener('touchend', restore);
  };
  el.addEventListener('mouseleave', restore);
  el.addEventListener('touchend', restore);
}

interface ThemeContextValue {
  isDark: boolean;
  isUltra: boolean;
  toggleTheme: () => void;
  toggleUltra: () => void;
  antdThemeConfig: ThemeConfig;
  palette: ModePalette;
}

const ThemeContext = createContext<ThemeContextValue | null>(null);

export function ThemeProvider({ children }: { children: ReactNode }) {
  const [isDark, setIsDark] = useState<boolean>(initialDark);
  const [isUltra, setIsUltra] = useState<boolean>(initialUltra);

  useLayoutEffect(() => {
    applyDom(isDark, isUltra);
    localStorage.setItem(STORAGE_DARK, String(isDark));
    localStorage.setItem(STORAGE_ULTRA, String(isUltra));
  }, [isDark, isUltra]);

  const toggleTheme = useCallback(() => setIsDark((v) => !v), []);
  const toggleUltra = useCallback(() => setIsUltra((v) => !v), []);

  const antdThemeConfig = useMemo(() => buildAntdThemeConfig(isDark, isUltra), [isDark, isUltra]);

  const value = useMemo<ThemeContextValue>(
    () => ({
      isDark,
      isUltra,
      toggleTheme,
      toggleUltra,
      antdThemeConfig,
      palette: modePalette(isDark, isUltra),
    }),
    [isDark, isUltra, toggleTheme, toggleUltra, antdThemeConfig],
  );

  return <ThemeContext.Provider value={value}>{children}</ThemeContext.Provider>;
}

export function useTheme(): ThemeContextValue {
  const ctx = useContext(ThemeContext);
  if (!ctx) throw new Error('useTheme must be used inside <ThemeProvider>');
  return ctx;
}

// Outside a ThemeProvider (Storybook, isolated tests) the palette follows the body's mode class.
export function useBrandPalette(): ModePalette {
  const ctx = useContext(ThemeContext);
  if (ctx) return ctx.palette;
  return modePalette(document.body.classList.contains('dark'), false);
}
