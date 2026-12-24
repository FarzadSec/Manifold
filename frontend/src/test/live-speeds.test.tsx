import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { LiveSpeedStore, frameFromReport } from '@/api/liveSpeeds';
import type { LiveReport } from '@/generated/zod';

class FakeSocket {
  isConnected = false;
  sent: unknown[] = [];
  private handlers = new Map<string, ((payload?: unknown) => void)[]>();
  on(event: string, handler: (payload?: unknown) => void) {
    this.handlers.set(event, [...(this.handlers.get(event) ?? []), handler]);
  }
  send(data: unknown) {
    this.sent.push(data);
  }
  emit(event: string, payload?: unknown) {
    if (event === 'connected') this.isConnected = true;
    if (event === 'disconnected') this.isConnected = false;
    for (const handler of this.handlers.get(event) ?? []) handler(payload);
  }
}

const frame = (down: number, extra: object = {}) => ({
  at: 1,
  intervalMs: 2000,
  total: { up: 0, down },
  inbounds: [{ id: 3, up: 0, down }],
  users: [{ email: 'a@x', up: 1, down }],
  top: [],
  ...extra,
});

const report: LiveReport = {
  at: 5,
  intervalMs: 2000,
  total: { up: 1, down: 90 },
  inbounds: [
    { id: 3, tag: 'a', remark: '', protocol: 'vless', up: 1, down: 90 },
    { id: 4, tag: 'b', remark: '', protocol: 'openvpn', up: 0, down: 0 },
  ],
  users: [
    { email: 'fast@x', up: 0, down: 80, engines: { xray: { up: 0, down: 80 } } },
    { email: 'Slow@x', up: 1, down: 10, engines: { openvpn: { up: 1, down: 10 } } },
  ],
};

describe('live speeds', () => {
  let socket: FakeSocket;
  let store: LiveSpeedStore;
  const key = Symbol('page');

  beforeEach(() => {
    vi.useFakeTimers();
    socket = new FakeSocket();
    store = new LiveSpeedStore(socket, async () => report);
  });
  afterEach(() => vi.useRealTimers());

  it('asks again after a reconnect and stops asking when the page is left', () => {
    store.request(key, { inbounds: true });
    expect(socket.sent).toEqual([]);
    socket.emit('connected');
    socket.emit('disconnected');
    socket.emit('connected');
    const ask = {
      type: 'live',
      payload: { inbounds: true, emails: [], top: 0, engine: '' },
    };
    expect(socket.sent).toEqual([ask, ask]);
    store.request(key, null);
    expect(socket.sent[2]).toEqual({ type: 'live', payload: null });
  });

  it('replaces every number with each frame, so a user who stopped has none', () => {
    store.request(key, { inbounds: true, emails: ['a@x'] });
    socket.emit('connected');
    socket.emit('live', frame(500));
    expect(store.snapshot().users.get('a@x')).toEqual({ up: 1, down: 500 });
    expect(store.snapshot().inbounds.get(3)).toEqual({ up: 0, down: 500 });
    socket.emit('live', frame(0, { inbounds: undefined, users: [] }));
    expect(store.snapshot().known).toBe(true);
    expect(store.snapshot().users.size).toBe(0);
    expect(store.snapshot().inbounds.size).toBe(0);
    expect(store.history()).toHaveLength(2);
  });

  it('forgets a number that no frame confirms, as after a lost connection or a closed laptop', () => {
    store.request(key, { emails: ['a@x'] });
    socket.emit('connected');
    socket.emit('live', frame(500));
    vi.advanceTimersByTime(5900);
    expect(store.snapshot().known).toBe(true);
    vi.advanceTimersByTime(200);
    expect(store.snapshot().known).toBe(false);
    expect(store.snapshot().users.size).toBe(0);

    socket.emit('live', frame(700));
    socket.emit('disconnected');
    expect(store.snapshot().known).toBe(false);
    expect(store.history()).toHaveLength(0);
  });

  it('drops a frame that arrives after the page was left', () => {
    store.request(key, { emails: ['a@x'] });
    socket.emit('connected');
    store.request(key, null);
    socket.emit('live', frame(500));
    expect(store.snapshot().known).toBe(false);
  });

  it('polls the API where the socket cannot get through, and stops once it can', async () => {
    store.request(key, { inbounds: true, emails: ['slow@x'], top: 1 });
    await vi.advanceTimersByTimeAsync(6100);
    expect(store.snapshot().users.get('Slow@x')).toEqual({ up: 1, down: 10 });
    expect([...store.snapshot().inbounds.keys()]).toEqual([3]);
    expect(store.snapshot().top.map((u) => u.email)).toEqual(['fast@x']);
    socket.emit('connected');
    socket.emit('live', frame(7));
    await vi.advanceTimersByTimeAsync(4000);
    expect(store.snapshot().total.down).toBe(7);
  });

  it('ranks the users of one engine by their speed on it', () => {
    const cut = frameFromReport(report, { top: 5, engine: 'openvpn' });
    expect(cut.top).toEqual([{ email: 'Slow@x', up: 1, down: 10 }]);
  });
});
