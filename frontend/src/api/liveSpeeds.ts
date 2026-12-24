import { useEffect, useMemo, useSyncExternalStore } from 'react';

import { getSharedWebSocketClient, type WebSocketClient } from '@/api/websocket';
import { LiveFrameSchema, LiveReportSchema } from '@/generated/zod';
import type { LiveFrame, LiveReport } from '@/generated/zod';
import { HttpUtil } from '@/utils';

export interface Speed {
  up: number;
  down: number;
}

export interface UserSpeed extends Speed {
  email: string;
}

/** What a page shows; the panel measures only while some page asks. */
export interface LiveRequest {
  inbounds?: boolean;
  emails?: readonly string[];
  top?: number;
  engine?: string;
  nodeId?: number;
}

/** Everything known right now. An inbound or user that is missing stands still. */
export interface LiveSpeeds {
  /** False until the first answer and again once answers stop: then nothing is known. */
  known: boolean;
  at: number;
  total: Speed;
  inbounds: ReadonlyMap<number, Speed>;
  users: ReadonlyMap<string, Speed>;
  top: readonly UserSpeed[];
}

const NOTHING: LiveSpeeds = {
  known: false,
  at: 0,
  total: { up: 0, down: 0 },
  inbounds: new Map(),
  users: new Map(),
  top: [],
};

const HISTORY_FRAMES = 60;
const MISSED_FRAMES = 3;
const DEFAULT_INTERVAL_MS = 2000;
const POLL_AFTER_MS = 6000;

function toSpeeds(frame: LiveFrame): LiveSpeeds {
  return {
    known: true,
    at: frame.at,
    total: frame.total ?? NOTHING.total,
    inbounds: new Map((frame.inbounds ?? []).map((s) => [s.id, { up: s.up, down: s.down }])),
    users: new Map(frame.users.map((s) => [s.email, { up: s.up, down: s.down }])),
    top: frame.top,
  };
}

/** Cuts the API's full report down to what the socket would have sent for the request. */
export function frameFromReport(report: LiveReport, request: LiveRequest): LiveFrame {
  const wanted = new Set((request.emails ?? []).map((email) => email.toLowerCase()));
  const top = request.engine
    ? report.users.flatMap((user) => {
        const part = user.engines?.[request.engine as string];
        return part ? [{ email: user.email, up: part.up, down: part.down }] : [];
      })
    : report.users;
  return {
    at: report.at,
    intervalMs: report.intervalMs,
    total: report.total,
    inbounds: report.inbounds?.filter((s) => s.up > 0 || s.down > 0),
    users: report.users.filter((user) => wanted.has(user.email.toLowerCase())),
    top: [...top].sort((a, b) => b.up + b.down - a.up - a.down).slice(0, request.top ?? 0),
  };
}

async function fetchReport(): Promise<LiveReport | null> {
  const msg = await HttpUtil.get('/panel/api/server/speeds', undefined, { silent: true });
  const parsed = LiveReportSchema.safeParse(msg?.success ? msg.obj : null);
  return parsed.success ? parsed.data : null;
}

/**
 * Holds the newest frame for whoever shows it. A frame says everything it was asked for, so it
 * replaces the last one, and no number outlives the connection it came over.
 */
export class LiveSpeedStore {
  private requests = new Map<symbol, LiveRequest>();
  private listeners = new Set<() => void>();
  private current = NOTHING;
  private frames: LiveSpeeds[] = [];
  private expiry: ReturnType<typeof setTimeout> | null = null;
  private poll: ReturnType<typeof setTimeout> | null = null;
  private sent = '';

  constructor(
    private readonly client: Pick<WebSocketClient, 'on' | 'send' | 'isConnected'>,
    private readonly report: () => Promise<LiveReport | null> = fetchReport,
  ) {
    client.on('live', (payload) => this.receive(payload));
    client.on('connected', () => {
      this.sent = '';
      this.ask();
    });
    client.on('disconnected', () => {
      this.clear();
      this.schedulePoll();
    });
    document.addEventListener('visibilitychange', () => {
      if (document.hidden) this.clear();
      this.ask();
    });
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  };

  snapshot = (): LiveSpeeds => this.current;

  /** The last two minutes, oldest first; it starts anew after every gap. */
  history = (): readonly LiveSpeeds[] => this.frames;

  request(key: symbol, request: LiveRequest | null): void {
    if (request) this.requests.set(key, request);
    else this.requests.delete(key);
    if (this.requests.size === 0) this.clear();
    this.ask();
  }

  private merged(): LiveRequest | null {
    if (this.requests.size === 0 || document.hidden) return null;
    const all = [...this.requests.values()];
    const ranked = all.find((r) => (r.top ?? 0) > 0);
    return {
      inbounds: all.some((r) => r.inbounds),
      emails: [...new Set(all.flatMap((r) => r.emails ?? []))].sort(),
      top: ranked?.top ?? 0,
      engine: ranked?.engine ?? '',
      nodeId: ranked?.nodeId,
    };
  }

  private ask(): void {
    const request = this.merged();
    const message = JSON.stringify(request);
    if (this.client.isConnected) {
      if (message !== this.sent) this.client.send({ type: 'live', payload: request });
      this.sent = message;
    }
    this.schedulePoll();
  }

  // A reverse proxy may not pass the socket; the page then asks the API at a calmer pace.
  private schedulePoll(): void {
    if (this.client.isConnected || !this.merged()) {
      if (this.poll) clearTimeout(this.poll);
      this.poll = null;
      return;
    }
    this.poll ??= setTimeout(() => void this.pollOnce(), POLL_AFTER_MS);
  }

  private async pollOnce(): Promise<void> {
    const report = await this.report().catch(() => null);
    const request = this.merged();
    this.poll = null;
    if (report && request && !this.client.isConnected) {
      this.take(frameFromReport(report, request), POLL_AFTER_MS / 2);
      this.poll = setTimeout(() => void this.pollOnce(), POLL_AFTER_MS / 2);
      return;
    }
    this.schedulePoll();
  }

  private receive(payload: unknown): void {
    const parsed = LiveFrameSchema.safeParse(payload);
    if (parsed.success && this.merged()) this.take(parsed.data, parsed.data.intervalMs);
  }

  private take(frame: LiveFrame, everyMs: number): void {
    this.current = toSpeeds(frame);
    this.frames = [...this.frames.slice(1 - HISTORY_FRAMES), this.current];
    if (this.expiry) clearTimeout(this.expiry);
    this.expiry = setTimeout(
      () => this.clear(),
      MISSED_FRAMES * Math.max(everyMs, DEFAULT_INTERVAL_MS),
    );
    this.emit();
  }

  private clear(): void {
    if (this.expiry) clearTimeout(this.expiry);
    this.expiry = null;
    if (!this.current.known && this.frames.length === 0) return;
    this.current = NOTHING;
    this.frames = [];
    this.emit();
  }

  private emit(): void {
    for (const listener of this.listeners) listener();
  }
}

let shared: LiveSpeedStore | null = null;

export function getLiveSpeedStore(): LiveSpeedStore {
  shared ??= new LiveSpeedStore(getSharedWebSocketClient());
  return shared;
}

/** Asks for live speeds while the component is mounted; the values come from the hooks below. */
export function useLiveRequest(request: LiveRequest): void {
  const key = useMemo(() => Symbol('live'), []);
  const wire = JSON.stringify(request);
  useEffect(() => {
    getLiveSpeedStore().request(key, JSON.parse(wire) as LiveRequest);
  }, [key, wire]);
  useEffect(() => () => getLiveSpeedStore().request(key, null), [key]);
}

export function useLiveSpeeds(): LiveSpeeds {
  const store = getLiveSpeedStore();
  return useSyncExternalStore(store.subscribe, store.snapshot);
}

export function useLiveHistory(): readonly LiveSpeeds[] {
  const store = getLiveSpeedStore();
  return useSyncExternalStore(store.subscribe, store.history);
}

/** One user's speed, so a frame redraws the cells that moved and not the table. */
export function useUserSpeed(email: string): Speed | undefined {
  const store = getLiveSpeedStore();
  const up = useSyncExternalStore(store.subscribe, () => store.snapshot().users.get(email)?.up);
  const down = useSyncExternalStore(store.subscribe, () => store.snapshot().users.get(email)?.down);
  return useMemo(
    () => (up === undefined || down === undefined ? undefined : { up, down }),
    [up, down],
  );
}
