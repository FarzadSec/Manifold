import { useQuery } from '@tanstack/react-query';

import { HttpUtil } from '@/utils';
import { keys } from '@/api/queryKeys';
import type { TunnelGroupLive, TunnelPort, TunnelRelay, TunnelView } from '@/generated/types';

async function fetchTunnels(): Promise<TunnelView[]> {
  const msg = await HttpUtil.get<TunnelView[]>('/panel/api/tunnels/list', undefined, {
    silent: true,
  });
  if (!msg?.success) throw new Error(msg?.msg || 'Failed to fetch tunnels');
  return Array.isArray(msg.obj) ? msg.obj : [];
}

async function fetchRelays(): Promise<TunnelRelay[]> {
  const msg = await HttpUtil.get<TunnelRelay[]>('/panel/api/tunnels/relays', undefined, {
    silent: true,
  });
  if (!msg?.success) throw new Error(msg?.msg || 'Failed to fetch relays');
  return Array.isArray(msg.obj) ? msg.obj : [];
}

// A tunnel's state changes on its own, so the list is read again while it is shown.
export function useTunnelsQuery(refetchInterval = 5000) {
  return useQuery({
    queryKey: keys.tunnels.list(),
    queryFn: fetchTunnels,
    refetchInterval,
  });
}

export function useTunnelRelaysQuery() {
  return useQuery({ queryKey: keys.tunnels.relays(), queryFn: fetchRelays });
}

async function fetchRelayEnds(relayId: number): Promise<TunnelView[]> {
  const msg = await HttpUtil.get<TunnelView[]>(
    `/panel/api/tunnels/relays/${relayId}/tunnels`,
    undefined,
    {
      silent: true,
    },
  );
  if (!msg?.success) throw new Error(msg?.msg || 'Failed to read the relay');
  return Array.isArray(msg.obj) ? msg.obj : [];
}

// The relay's own ends, for what only the relay can measure: a reverse tunnel's paths.
export function useRelayEndsQuery(relayId: number) {
  return useQuery({
    queryKey: keys.tunnels.relayEnds(relayId),
    queryFn: () => fetchRelayEnds(relayId),
    enabled: relayId > 0,
    refetchInterval: 10000,
    retry: false,
  });
}

// Reading the connection table costs a busy server something, so it is asked no more often than this.
const LIVE_INTERVAL = 5000;

async function fetchGroupsLive(relayId: number): Promise<TunnelGroupLive[]> {
  const url =
    relayId > 0
      ? `/panel/api/tunnels/relays/${relayId}/groups`
      : '/panel/api/tunnels/groups/status';
  const msg = await HttpUtil.get<TunnelGroupLive[]>(url, undefined, { silent: true });
  if (!msg?.success) throw new Error(msg?.msg || 'Failed to read the groups');
  return Array.isArray(msg.obj) ? msg.obj : [];
}

// How the groups of one server run now: this one's (relayId 0), or those of a relay it manages.
export function useGroupsLiveQuery(relayId: number, enabled: boolean) {
  return useQuery({
    queryKey: keys.tunnels.groupsLive(relayId),
    queryFn: () => fetchGroupsLive(relayId),
    enabled,
    refetchInterval: LIVE_INTERVAL,
    retry: false,
  });
}

async function fetchPorts(id: number): Promise<TunnelPort[]> {
  const msg = await HttpUtil.get<TunnelPort[]>(`/panel/api/tunnels/ports/${id}`, undefined, {
    silent: true,
  });
  if (!msg?.success) throw new Error(msg?.msg || 'Failed to read the ports');
  return Array.isArray(msg.obj) ? msg.obj : [];
}

export function useTunnelPortsQuery(id: number) {
  return useQuery({
    queryKey: keys.tunnels.ports(id),
    queryFn: () => fetchPorts(id),
    enabled: id > 0,
    refetchInterval: LIVE_INTERVAL,
    retry: false,
  });
}
