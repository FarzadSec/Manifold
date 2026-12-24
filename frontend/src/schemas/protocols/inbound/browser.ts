import { z } from 'zod';

import { L2tpClientSchema } from './l2tp';

// A browser signs in with the account's name and password, as an L2TP device does.
export const BrowserClientSchema = L2tpClientSchema;
export type BrowserClient = z.infer<typeof BrowserClientSchema>;

// The panel refuses the same names on save (internal/browserproxy/settings.go).
export function isBrowserDomain(value: string): boolean {
  const host = value.trim().replace(/\.$/, '');
  if (/^\d{1,3}(\.\d{1,3}){3}$/.test(host)) return host.split('.').every((n) => Number(n) <= 255);
  return (
    host.length <= 253 &&
    /^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/i.test(host)
  );
}

export const BrowserServerSchema = z.object({
  domain: z
    .string()
    .default('')
    .refine(isBrowserDomain, { message: 'pages.inbounds.browser.domainInvalid' }),
  certificateFile: z
    .string()
    .default('')
    .refine((v) => v.trim() !== '', { message: 'pages.inbounds.browser.certMissing' }),
  keyFile: z
    .string()
    .default('')
    .refine((v) => v.trim() !== '', { message: 'pages.inbounds.browser.certMissing' }),
});
export type BrowserServer = z.infer<typeof BrowserServerSchema>;

export const BrowserInboundSettingsSchema = z.object({
  server: BrowserServerSchema.optional(),
  clients: z.array(BrowserClientSchema).default([]),
});
export type BrowserInboundSettings = z.infer<typeof BrowserInboundSettingsSchema>;
