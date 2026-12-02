import { keepPreviousData, useQuery } from '@tanstack/react-query';

import { HttpUtil } from '@/utils';
import { keys } from '@/api/queryKeys';
import type { TunnelGroupView, TunnelHistory } from '@/generated/types';

export type TunnelHistorySpan = '5m' | '1h';

async function fetchHistory(span: TunnelHistorySpan): Promise<TunnelHistory> {
  const msg = await HttpUtil.get<TunnelHistory>(
    '/panel/api/tunnels/history',
    { span },
    {
      silent: true,
    },
  );
  if (!msg?.success || !msg.obj) throw new Error(msg?.msg || 'Failed to fetch tunnel history');
  return {
    step: msg.obj.step,
    samples: msg.obj.samples ?? [],
    changes: msg.obj.changes ?? [],
  };
}

// The hour's samples are 30 s apart, so reading it more often only repeats them.
export function useTunnelHistoryQuery(span: TunnelHistorySpan, enabled = true) {
  return useQuery({
    queryKey: keys.tunnels.history(span),
    queryFn: () => fetchHistory(span),
    refetchInterval: span === '1h' ? 30_000 : 3000,
    placeholderData: keepPreviousData,
    enabled,
  });
}

async function fetchGroups(): Promise<TunnelGroupView[]> {
  const msg = await HttpUtil.get<TunnelGroupView[]>('/panel/api/tunnels/groups', undefined, {
    silent: true,
  });
  return msg?.success && Array.isArray(msg.obj) ? msg.obj : [];
}

// Same key and answer as the tunnels page's groups card, so both share one cache entry.
export function useTunnelGroupsQuery() {
  return useQuery({
    queryKey: keys.tunnels.groups(),
    queryFn: fetchGroups,
    refetchInterval: 10_000,
  });
}
