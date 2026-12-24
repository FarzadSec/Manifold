import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';

import { HttpUtil } from '@/utils';
import { parseMsg } from '@/utils/zodValidate';
import { keys } from '@/api/queryKeys';
import { postJson } from '@/api/queries/useAccess';
import { ClientLimitsSchema } from '@/generated/zod';
import type { ClientLimits, DisconnectRequest } from '@/generated/types';

async function fetchClientLimits(email: string): Promise<ClientLimits> {
  const msg = await HttpUtil.get(
    `/panel/api/clients/limits/${encodeURIComponent(email)}`,
    undefined,
    { silent: true },
  );
  if (!msg?.success || !msg.obj) throw new Error(msg?.msg || 'Failed to fetch the limits');
  return parseMsg(msg, ClientLimitsSchema, 'client-limits').obj as ClientLimits;
}

// Each answer asks the client's nodes, so it is read only while its window is open.
export function useClientLimits(email: string, enabled: boolean) {
  const queryClient = useQueryClient();
  const query = useQuery({
    queryKey: keys.clients.limits(email),
    queryFn: () => fetchClientLimits(email),
    enabled: enabled && email !== '',
    refetchInterval: 10_000,
  });
  const disconnect = useMutation({
    mutationFn: (session: DisconnectRequest) =>
      postJson(`/panel/api/clients/disconnect/${encodeURIComponent(email)}`, session),
    onSettled: () => queryClient.invalidateQueries({ queryKey: keys.clients.limits(email) }),
  });
  return {
    limits: query.data,
    disconnect: disconnect.mutate,
    disconnecting: disconnect.isPending ? disconnect.variables.id : '',
  };
}
