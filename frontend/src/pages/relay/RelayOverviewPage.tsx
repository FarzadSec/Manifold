import { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useQueryClient } from '@tanstack/react-query';
import { Button, Card, ConfigProvider, Layout, Result, Skeleton, Tooltip, message } from 'antd';
import {
  ExperimentOutlined,
  ImportOutlined,
  KeyOutlined,
  PlusOutlined,
  SyncOutlined,
} from '@ant-design/icons';

import AppSidebar from '@/layouts/AppSidebar';
import { useTheme } from '@/hooks/useTheme';
import { useMediaQuery } from '@/hooks/useMediaQuery';
import { useStatusQuery } from '@/api/queries/useStatusQuery';
import { useTunnelRelaysQuery, useTunnelsQuery } from '@/api/queries/useTunnelsQuery';
import { useTunnelGroupsQuery, useTunnelHistoryQuery } from '@/api/queries/useTunnelHistoryQuery';
import { keys } from '@/api/queryKeys';
import type { TunnelBenchPick, TunnelRequest, TunnelView } from '@/generated/types';
import { HttpUtil, SizeFormatter } from '@/utils';
import { setMessageInstance } from '@/utils/messageBus';
import { useOverviewHistory } from '@/pages/index/useOverviewHistory';
import TunnelFormModal from '@/pages/tunnels/TunnelFormModal';
import { pickToRequest } from '@/pages/tunnels/benchInfo';
import RelayTopology, { type Rate } from './RelayTopology';
import RelayCharts from './RelayCharts';
import RelayVitals from './RelayVitals';
import RelayAlerts from './RelayAlerts';
import PortMapCard from './PortMapCard';
import RelayOnboarding from './RelayOnboarding';
import RelayDetailDrawer, { type RelaySelection } from './RelayDetailDrawer';
import { BenchDrawer, ImportCodeModal, PairingModal, RelayTokenModal } from './RelayModals';
import { deriveHistory, healthOf, lastValue } from './relayModel';
import './RelayOverview.css';

const TUNNELS_POLL_MS = 2500;

function Kpi({
  label,
  value,
  foot,
  footDir,
}: {
  label: string;
  value: string;
  foot?: string;
  footDir?: string;
}) {
  const { i18n } = useTranslation();
  return (
    <div className="relay-kpi" role="group" aria-label={label} dir={i18n.dir()}>
      <div className="relay-kpi-label">{label}</div>
      <div className="relay-kpi-value">
        <bdi dir="ltr">{value}</bdi>
      </div>
      {foot && <div className="relay-kpi-foot">{footDir ? foot : <bdi dir="ltr">{foot}</bdi>}</div>}
    </div>
  );
}

// The overview of Manifold Relay, the tunnel edition: its tunnels as a live graph, their traffic and
// quality over time, what needs a look, and the ports it answers on.
export default function RelayOverviewPage() {
  const { t, i18n } = useTranslation();
  const { isDark, isUltra, antdThemeConfig } = useTheme();
  const { isMobile } = useMediaQuery();
  const queryClient = useQueryClient();
  const [messageApi, messageHolder] = message.useMessage();
  useEffect(() => {
    setMessageInstance(messageApi);
  }, [messageApi]);

  const tunnelsQuery = useTunnelsQuery(TUNNELS_POLL_MS);
  const relays = useTunnelRelaysQuery();
  const groupsQuery = useTunnelGroupsQuery();
  const recent = useTunnelHistoryQuery('5m');
  const { status, fetched, fetchError } = useStatusQuery();
  const sysHistory = useOverviewHistory(status, fetched && !fetchError);

  const tunnels = useMemo(() => tunnelsQuery.data ?? [], [tunnelsQuery.data]);
  const groups = useMemo(() => groupsQuery.data ?? [], [groupsQuery.data]);
  const samples = useMemo(() => recent.data?.samples ?? [], [recent.data]);
  const derived = useMemo(() => deriveHistory(samples), [samples]);
  // The newest sample's time stands for now, so ages shown stay put between polls.
  const sampledAt = samples.at(-1)?.t ?? 0;
  const rates = useMemo(() => {
    const out = new Map<number, Rate>();
    for (const [id, s] of derived.tunnels)
      out.set(id, { rx: lastValue(s.rx.slice(-1)), tx: lastValue(s.tx.slice(-1)) });
    return out;
  }, [derived]);

  const [selection, setSelection] = useState<RelaySelection>(null);
  const [formOpen, setFormOpen] = useState(false);
  const [editing, setEditing] = useState<TunnelView | null>(null);
  const [draft, setDraft] = useState<TunnelRequest | null>(null);
  const [importOpen, setImportOpen] = useState(false);
  const [tokenOpen, setTokenOpen] = useState(false);
  const [benchOpen, setBenchOpen] = useState(false);
  const [pairingFor, setPairingFor] = useState<TunnelView | null>(null);

  const refresh = () => queryClient.invalidateQueries({ queryKey: keys.tunnels.root() });

  function openForm(tunnel: TunnelView | null, nextDraft: TunnelRequest | null = null) {
    setEditing(tunnel);
    setDraft(nextDraft);
    setFormOpen(true);
  }

  function applyPick(pick: TunnelBenchPick) {
    setBenchOpen(false);
    openForm(null, pickToRequest(pick, pick.key.replaceAll(':', '-')));
  }

  async function toggle(tunnel: TunnelView, enable: boolean) {
    await HttpUtil.post(
      `/panel/api/tunnels/update/${tunnel.id}`,
      {
        name: tunnel.name,
        kind: tunnel.kind,
        role: tunnel.role,
        enable,
        relayId: tunnel.relayId,
        settings: tunnel.settings,
      },
      { headers: { 'Content-Type': 'application/json' } },
    );
    void refresh();
  }

  async function resync() {
    const msg = await HttpUtil.post<string[]>('/panel/api/tunnels/resync', undefined, {
      silent: true,
    });
    if (!msg.success) return;
    const failed = msg.obj ?? [];
    if (failed.length === 0) messageApi.success(t('pages.tunnels.resyncDone'));
    else messageApi.error(failed.join('\n'));
  }

  const counts = tunnels.reduce<Record<string, number>>((acc, x) => {
    const h = healthOf(x);
    acc[h] = (acc[h] ?? 0) + 1;
    return acc;
  }, {});
  const enabled = tunnels.filter((x) => x.enable).length;
  const answering = (counts.up ?? 0) + (counts.degraded ?? 0);
  const answeringEnds = tunnels.filter((x) => healthOf(x) === 'up' || healthOf(x) === 'degraded');
  const latencies = answeringEnds.map((x) => x.status?.latencyMs ?? 0).filter((v) => v > 0);
  const meanLatency = latencies.length
    ? latencies.reduce((a, b) => a + b, 0) / latencies.length
    : 0;
  const worstLoss = Math.max(0, ...answeringEnds.map((x) => x.status?.loss ?? 0));
  const totalRx = lastValue(derived.total.rx);
  const totalTx = lastValue(derived.total.tx);
  const transferred = tunnels.reduce(
    (acc, x) => ({ rx: acc.rx + (x.status?.rxBytes ?? 0), tx: acc.tx + (x.status?.txBytes ?? 0) }),
    { rx: 0, tx: 0 },
  );
  const relayHost = window.location.hostname;
  const empty = tunnelsQuery.isSuccess && tunnels.length === 0;

  const pageClass = ['relay-page', isDark ? 'is-dark' : '', isUltra ? 'is-ultra' : '']
    .filter(Boolean)
    .join(' ');

  const actions = (
    <div className="relay-head-actions">
      <Button type="primary" icon={<PlusOutlined aria-hidden />} onClick={() => openForm(null)}>
        {isMobile ? null : t('pages.tunnels.add')}
      </Button>
      <Button icon={<ImportOutlined aria-hidden />} onClick={() => setImportOpen(true)}>
        {isMobile ? null : t('pages.tunnels.importCode')}
      </Button>
      <Button icon={<ExperimentOutlined aria-hidden />} onClick={() => setBenchOpen(true)}>
        {isMobile ? null : t('pages.relay.actions.bench')}
      </Button>
      <Button icon={<KeyOutlined aria-hidden />} onClick={() => setTokenOpen(true)}>
        {isMobile ? null : t('pages.relay.actions.token')}
      </Button>
      {(relays.data?.length ?? 0) > 0 && (
        <Tooltip title={t('pages.tunnels.resyncHint')}>
          <Button icon={<SyncOutlined aria-hidden />} onClick={() => void resync()}>
            {isMobile ? null : t('pages.tunnels.resync')}
          </Button>
        </Tooltip>
      )}
    </div>
  );

  let content;
  if (tunnelsQuery.isError) {
    content = (
      <Result
        status="error"
        title={t('somethingWentWrong')}
        subTitle={String(tunnelsQuery.error)}
        extra={<Button onClick={() => void tunnelsQuery.refetch()}>{t('refresh')}</Button>}
      />
    );
  } else {
    content = (
      <div className="relay-ov">
        <div className="relay-head">
          <div className="relay-head-title">
            <h1>{t('pages.tunnels.editionName')}</h1>
            <span className="relay-head-sub">
              {[relayHost, window.X_UI_CUR_VER ? `v${window.X_UI_CUR_VER}` : '']
                .filter(Boolean)
                .join(' · ')}
            </span>
          </div>
          {actions}
        </div>

        <div className="relay-kpis">
          <Kpi
            label={t('pages.relay.kpi.tunnels')}
            value={`${answering} / ${enabled}`}
            footDir={i18n.dir()}
            foot={t('pages.relay.kpi.tunnelsFoot', {
              down: counts.down ?? 0,
              degraded: counts.degraded ?? 0,
            })}
          />
          <Kpi
            label={t('pages.relay.kpi.throughput')}
            value={`↓ ${SizeFormatter.speedFormat(totalRx)}`}
            foot={`↑ ${SizeFormatter.speedFormat(totalTx)}`}
          />
          <Kpi
            label={t('pages.relay.kpi.quality')}
            value={meanLatency > 0 ? `${meanLatency.toFixed(0)} ms` : '—'}
            footDir={i18n.dir()}
            foot={t('pages.relay.kpi.qualityFoot', { loss: worstLoss.toFixed(0) })}
          />
          <Kpi
            label={t('pages.relay.kpi.transferred')}
            value={`↓ ${SizeFormatter.sizeFormat(transferred.rx)}`}
            foot={`↑ ${SizeFormatter.sizeFormat(transferred.tx)}`}
          />
        </div>

        <div className="relay-main">
          <div className="relay-primary">
            {empty ? (
              <RelayOnboarding
                onToken={() => setTokenOpen(true)}
                onImport={() => setImportOpen(true)}
                onBench={() => setBenchOpen(true)}
                onAdd={() => openForm(null)}
              />
            ) : (
              <Card
                size="small"
                className="relay-card relay-topology-card"
                title={t('pages.relay.topology.title')}
              >
                {tunnelsQuery.isLoading ? (
                  <Skeleton active paragraph={{ rows: 8 }} />
                ) : (
                  <RelayTopology
                    tunnels={tunnels}
                    groups={groups}
                    rates={rates}
                    relayLabel={relayHost}
                    compact={isMobile}
                    onSelectTunnel={(id) => setSelection({ type: 'tunnel', id })}
                    onSelectPeer={(key) => setSelection({ type: 'peer', key })}
                  />
                )}
              </Card>
            )}
            {!empty && <RelayCharts tunnels={tunnels} recent={recent.data} isMobile={isMobile} />}
          </div>
          <div className="relay-side">
            <RelayVitals status={status} history={sysHistory} />
            <RelayAlerts
              tunnels={tunnels}
              changes={recent.data?.changes ?? []}
              now={sampledAt}
              status={status}
              onSelectTunnel={(id) => setSelection({ type: 'tunnel', id })}
            />
          </div>
        </div>

        {!empty && (
          <PortMapCard
            tunnels={tunnels}
            groups={groups}
            onSelectTunnel={(id) => setSelection({ type: 'tunnel', id })}
          />
        )}
      </div>
    );
  }

  return (
    <ConfigProvider theme={antdThemeConfig}>
      {messageHolder}
      <Layout className={pageClass}>
        <AppSidebar />
        <Layout className="content-shell">
          <Layout.Content id="content-layout" className="content-area">
            {content}
          </Layout.Content>
        </Layout>

        <RelayDetailDrawer
          selection={selection}
          tunnels={tunnels}
          groups={groups}
          samples={samples}
          now={sampledAt}
          rates={rates}
          isMobile={isMobile}
          onClose={() => setSelection(null)}
          onSelect={setSelection}
          onEdit={(tunnel) => openForm(tunnel)}
          onToggle={(tunnel, enable) => void toggle(tunnel, enable)}
          onPairing={setPairingFor}
        />
        <TunnelFormModal
          open={formOpen}
          tunnel={editing}
          draft={draft}
          relays={relays.data ?? []}
          onClose={(saved) => {
            setFormOpen(false);
            if (saved) void refresh();
          }}
        />
        <ImportCodeModal
          open={importOpen}
          onClose={(saved) => {
            setImportOpen(false);
            if (saved) void refresh();
          }}
        />
        <RelayTokenModal open={tokenOpen} onClose={() => setTokenOpen(false)} />
        <BenchDrawer
          open={benchOpen}
          isMobile={isMobile}
          onClose={() => setBenchOpen(false)}
          onUsePick={applyPick}
        />
        <PairingModal
          key={pairingFor?.id ?? 0}
          tunnel={pairingFor}
          onClose={() => setPairingFor(null)}
        />
      </Layout>
    </ConfigProvider>
  );
}
