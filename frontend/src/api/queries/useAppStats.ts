import { useQuery } from '@tanstack/react-query';
import { z } from 'zod';

import { keys } from '@/api/queryKeys';
import { AppConnStatSchema } from '@/generated/zod';
import type { AppConnStat } from '@/generated/types';
import { HttpUtil } from '@/utils';
import { parseMsg } from '@/utils/zodValidate';

const AppConnStatListSchema = z.array(AppConnStatSchema);
const NO_STATS: AppConnStat[] = [];

async function fetchAppStats(hours: number): Promise<AppConnStat[]> {
  const msg = await HttpUtil.get('/panel/api/app/stats', { hours }, { silent: true });
  if (!msg?.success) throw new Error(msg?.msg || 'Failed to fetch app connection stats');
  const validated = parseMsg(msg, AppConnStatListSchema, 'app-stats');
  return Array.isArray(validated.obj) ? validated.obj : [];
}

export function useAppStats(hours: number) {
  const query = useQuery({
    queryKey: keys.appStats.list(hours),
    queryFn: () => fetchAppStats(hours),
    refetchInterval: 60_000,
  });
  return {
    stats: query.data ?? NO_STATS,
    loading: query.isFetching,
    fetchError: query.error ? (query.error as Error).message : '',
    refresh: () => query.refetch(),
  };
}
