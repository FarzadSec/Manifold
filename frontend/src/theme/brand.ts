// Manifold's visual identity: lapis surfaces with a firouzeh (turquoise) accent and a
// saffron counterpart, after the tilework the panel's Persian operators know.

export interface ModePalette {
  bgLayout: string;
  bgContainer: string;
  bgElevated: string;
  bgSider: string;
  border: string;
  borderSecondary: string;
  text: string;
  textSecondary: string;
  textTertiary: string;
  primary: string;
  primaryHover: string;
  primaryActive: string;
  // Text and icons drawn on a solid primary fill.
  onPrimary: string;
  success: string;
  warning: string;
  error: string;
  info: string;
  // Two-series charts: the first is the larger flow (download, TCP).
  series: readonly [string, string];
}

const LIGHT: ModePalette = {
  bgLayout: '#eef2f7',
  bgContainer: '#ffffff',
  bgElevated: '#ffffff',
  bgSider: '#ffffff',
  border: '#d3dbe6',
  borderSecondary: '#e3e8f0',
  text: '#0e1b2e',
  textSecondary: '#4a5970',
  textTertiary: '#5b6b82',
  primary: '#0b7a73',
  primaryHover: '#0d8f86',
  primaryActive: '#08605a',
  onPrimary: '#ffffff',
  success: '#237804',
  warning: '#b35c00',
  error: '#cf1322',
  info: '#1d5fc4',
  series: ['#008f86', '#c9690a'],
};

const DARK: ModePalette = {
  bgLayout: '#0d1628',
  bgContainer: '#131e33',
  bgElevated: '#1a2740',
  bgSider: '#0a1222',
  border: '#2a3a57',
  borderSecondary: '#1f2d47',
  text: '#e7edf6',
  textSecondary: '#a6b3c7',
  textTertiary: '#8e9db4',
  primary: '#2fc7b8',
  primaryHover: '#52d6c9',
  primaryActive: '#22a99c',
  onPrimary: '#04211e',
  success: '#49c46b',
  warning: '#f0a63c',
  error: '#ff6b6b',
  info: '#5aa2ff',
  series: ['#22aa9e', '#db8526'],
};

// Ultra keeps true black for OLED screens; only the surfaces change.
const ULTRA: ModePalette = {
  ...DARK,
  bgLayout: '#000000',
  bgContainer: '#0a0f1a',
  bgElevated: '#121a2a',
  bgSider: '#03060c',
  border: '#1f2b40',
  borderSecondary: '#151f31',
};

export function modePalette(isDark: boolean, isUltra: boolean): ModePalette {
  if (!isDark) return LIGHT;
  return isUltra ? ULTRA : DARK;
}

export const FONT_FAMILY =
  "Inter, 'Vazirmatn', system-ui, -apple-system, 'Segoe UI', Roboto, 'Noto Sans', 'Noto Sans Arabic', Tahoma, sans-serif";
export const FONT_FAMILY_CODE =
  "'JetBrains Mono', ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace";

// Categorical slots in a fixed, colour-vision checked order; a protocol keeps its colour
// wherever it appears, and anything past these folds into "other".
const CATEGORICAL_LIGHT = [
  '#257de0',
  '#f47230',
  '#00b894',
  '#f2a600',
  '#ee7fac',
  '#008a17',
  '#6a4ce2',
  '#ec4647',
] as const;
const CATEGORICAL_DARK = [
  '#338ced',
  '#e76624',
  '#00a888',
  '#d28e05',
  '#e24d8b',
  '#0aac23',
  '#9887ef',
  '#eb6263',
] as const;

export const PROTOCOL_SLOTS: Record<string, number> = {
  vless: 0,
  vmess: 1,
  trojan: 2,
  shadowsocks: 3,
  wireguard: 4,
  hysteria: 5,
  openvpn: 6,
  amneziawg: 7,
};

export function protocolColor(protocol: string, isDark: boolean): string | null {
  const slot = PROTOCOL_SLOTS[protocol];
  if (slot === undefined) return null;
  return (isDark ? CATEGORICAL_DARK : CATEGORICAL_LIGHT)[slot];
}

export const OTHER_PROTOCOL_COLOR = { light: '#8c99ad', dark: '#5d6c86' } as const;
