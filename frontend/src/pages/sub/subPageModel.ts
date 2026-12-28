const DAY_MS = 86_400_000;

export type SubStatus = 'active' | 'unlimited' | 'expired' | 'depleted' | 'disabled';

export interface SubUsage {
  enabled: boolean;
  usedByte: number;
  totalByte: number;
  expireMs: number;
}

export function resolveSubStatus(sub: SubUsage, now: number): SubStatus {
  if (!sub.enabled) return 'disabled';
  if (sub.expireMs > 0 && now >= sub.expireMs) return 'expired';
  if (sub.totalByte > 0 && sub.usedByte >= sub.totalByte) return 'depleted';
  if (sub.totalByte <= 0 && sub.expireMs === 0) return 'unlimited';
  return 'active';
}

export function daysUntil(expireMs: number, now: number): number | null {
  if (expireMs <= 0) return null;
  return Math.max(0, Math.ceil((expireMs - now) / DAY_MS));
}

export function usagePercent(usedByte: number, totalByte: number): number {
  if (totalByte <= 0) return 0;
  const pct = (usedByte / totalByte) * 100;
  return Number.isFinite(pct) ? Math.min(100, Math.max(0, pct)) : 0;
}

export type GuidePlatform = 'android' | 'ios' | 'windows' | 'macos' | 'linux';
export const GUIDE_PLATFORMS: GuidePlatform[] = ['android', 'ios', 'windows', 'macos', 'linux'];

export type SubTab = 'v2ray' | 'wireguard' | 'openvpn' | 'l2tp' | 'app' | 'browser';
export const SUB_TABS: SubTab[] = ['v2ray', 'wireguard', 'openvpn', 'l2tp', 'app', 'browser'];

export function detectGuidePlatform(userAgent: string, maxTouchPoints = 0): GuidePlatform {
  if (/android/i.test(userAgent)) return 'android';
  if (/iphone|ipad|ipod/i.test(userAgent)) return 'ios';
  // iPadOS asks for the desktop site with a Mac agent; its touch screen tells it apart.
  if (/macintosh|mac os x/i.test(userAgent)) return maxTouchPoints > 1 ? 'ios' : 'macos';
  if (/windows/i.test(userAgent)) return 'windows';
  if (/linux|x11|cros/i.test(userAgent)) return 'linux';
  return 'android';
}

export function defaultTab(
  tabs: SubTab[],
  platform: GuidePlatform,
  requested?: string,
): SubTab | undefined {
  const asked = tabs.find((tab) => tab === requested);
  if (asked) return asked;
  if (tabs.includes('app') && platform !== 'ios') return 'app';
  return tabs[0];
}

/** A route of the subscription server under the subscription link, e.g. wireguard/all.zip. */
export function subFileUrl(subUrl: string, path: string): string {
  const base = subUrl.split(/[?#]/, 1)[0].replace(/\/+$/, '');
  return `${base}/${path}`;
}

/** The account in a download's name, as the server writes it (service.PackName). */
export function fileOwner(username: string): string {
  return (
    username.replace(/[^A-Za-z0-9._@-]+/g, '_').replace(/^[_.]+|[_.]+$/g, '') || 'subscription'
  );
}

const ARABIC_SCRIPT = /[\u0600-\u06ff\u0750-\u077f\ufb50-\ufdff\ufe70-\ufeff]/;

// A command or English line inside a Persian guide reads left to right; any line with Persian in it
// keeps the page's direction, even when it starts with an English word.
export function lineDirection(line: string, pageDir: 'rtl' | 'ltr'): 'ltr' | undefined {
  if (pageDir !== 'rtl' || ARABIC_SCRIPT.test(line) || !/[A-Za-z0-9]/.test(line)) return undefined;
  return 'ltr';
}

export interface SubApp {
  name: string;
  url: string;
}

export interface SubAppSource {
  subUrl: string;
  sId: string;
  subTitle: string;
}

export function buildSubApps({
  subUrl,
  sId,
  subTitle,
}: SubAppSource): Record<GuidePlatform, SubApp[]> {
  const encSub = encodeURIComponent(subUrl);
  const profileName = encodeURIComponent(subTitle || sId);

  const v2box = {
    name: 'V2Box',
    url: `v2box://install-sub?url=${encSub}&name=${encodeURIComponent(sId)}`,
  };
  const singBox = {
    name: 'Sing-box',
    url: `sing-box://import-remote-profile?url=${encSub}#${profileName}`,
  };
  const hiddify = { name: 'Hiddify', url: `hiddify://import/${subUrl}#${profileName}` };
  const v2raytun = { name: 'V2RayTun', url: `v2raytun://import/${subUrl}` };
  const happ = { name: 'Happ', url: `happ://add/${subUrl}` };
  const incy = { name: 'Incy', url: `incy://add/${subUrl}` };
  const rocketSource = `${subUrl}${subUrl.includes('?') ? '&' : '?'}flag=shadowrocket`;
  const rocketRemark = encodeURIComponent(subTitle || sId || 'Subscription');

  return {
    android: [
      { name: 'V2RayNG', url: `v2rayng://install-config?url=${encSub}` },
      hiddify,
      happ,
      v2box,
      singBox,
      v2raytun,
      incy,
    ],
    ios: [
      { name: 'Streisand', url: `streisand://import/${encSub}` },
      happ,
      v2box,
      {
        name: 'Shadowrocket',
        url: `shadowrocket://add/sub://${btoa(rocketSource)}?remark=${rocketRemark}`,
      },
      v2raytun,
      incy,
    ],
    windows: [hiddify],
    macos: [hiddify],
    linux: [hiddify],
  };
}

export interface SubPageFile {
  n: number;
  name: string;
  title: string;
  flag?: string;
  city?: string;
  detail?: string;
  body?: string;
}
