import { PROTOCOL_SLOTS } from '@/theme/brand';

export interface ProtocolMixRow {
  protocol: string;
  services: number;
  users: number;
  folded: string[];
}

export interface ProtocolMix {
  rows: ProtocolMixRow[];
  totalServices: number;
}

interface SlimRecord {
  protocol?: unknown;
  enable?: unknown;
  clientStats?: unknown;
}

export const OTHER_PROTOCOL = 'other';

function activeEmails(clientStats: unknown): string[] {
  if (!Array.isArray(clientStats)) return [];
  const out: string[] = [];
  for (const stat of clientStats) {
    if (!stat || typeof stat !== 'object') continue;
    const { email, enable } = stat as { email?: unknown; enable?: unknown };
    if (typeof email === 'string' && email && enable !== false) out.push(email);
  }
  return out;
}

// Running services and their active users per protocol, from the slim inbound list. Protocols
// without a colour slot share one "other" row so no two protocols ever wear the same colour.
export function protocolMix(inbounds: readonly unknown[]): ProtocolMix {
  const byProtocol = new Map<string, { services: number; users: Set<string> }>();
  const folded: string[] = [];
  let totalServices = 0;
  for (const raw of inbounds) {
    if (!raw || typeof raw !== 'object') continue;
    const record = raw as SlimRecord;
    if (typeof record.protocol !== 'string' || !record.protocol) continue;
    if (record.enable === false) continue;
    const own = record.protocol in PROTOCOL_SLOTS;
    const key = own ? record.protocol : OTHER_PROTOCOL;
    if (!own && !folded.includes(record.protocol)) folded.push(record.protocol);
    const entry = byProtocol.get(key) ?? { services: 0, users: new Set<string>() };
    entry.services += 1;
    for (const email of activeEmails(record.clientStats)) entry.users.add(email);
    byProtocol.set(key, entry);
    totalServices += 1;
  }
  const rows = [...byProtocol.entries()].map(([protocol, entry]) => ({
    protocol,
    services: entry.services,
    users: entry.users.size,
    folded: protocol === OTHER_PROTOCOL ? folded : [],
  }));
  rows.sort((a, b) => {
    if ((a.protocol === OTHER_PROTOCOL) !== (b.protocol === OTHER_PROTOCOL)) {
      return a.protocol === OTHER_PROTOCOL ? 1 : -1;
    }
    return b.users - a.users || b.services - a.services;
  });
  return { rows, totalServices };
}
