import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Card, Segmented, Select, Space, theme } from 'antd';

import { Sparkline } from '@/components/viz';
import type { TunnelHistory, TunnelView } from '@/generated/types';
import { useTunnelHistoryQuery, type TunnelHistorySpan } from '@/api/queries/useTunnelHistoryQuery';
import { SizeFormatter } from '@/utils';
import {
  combinedQuality,
  deriveHistory,
  holdGaps,
  lastValue,
  probeHistory,
  zeroGaps,
} from './relayModel';

interface RelayChartsProps {
  tunnels: TunnelView[];
  recent?: TunnelHistory;
  isMobile: boolean;
}

function clock(ms: number, withSeconds: boolean): string {
  const d = new Date(ms);
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${pad(d.getHours())}:${pad(d.getMinutes())}${withSeconds ? `:${pad(d.getSeconds())}` : ''}`;
}

const ms = (v: number) => `${v.toFixed(0)} ms`;
const pct = (v: number) => `${v.toFixed(1)}%`;

export default function RelayCharts({ tunnels, recent, isMobile }: RelayChartsProps) {
  const { t } = useTranslation();
  const { token } = theme.useToken();
  const [span, setSpan] = useState<TunnelHistorySpan>('5m');
  const [selected, setSelected] = useState<number | 'all'>('all');
  const hour = useTunnelHistoryQuery('1h', span === '1h');
  const history = span === '1h' ? hour.data : recent;
  const samples = useMemo(() => history?.samples ?? [], [history]);
  const derived = useMemo(() => deriveHistory(samples), [samples]);
  const tunnelId = selected !== 'all' && tunnels.some((x) => x.id === selected) ? selected : 'all';

  const view = useMemo(() => {
    const labels = derived.times.map((x) => clock(x, span === '5m'));
    if (tunnelId === 'all') {
      const q = combinedQuality(derived);
      return {
        labels,
        rx: derived.total.rx,
        tx: derived.total.tx,
        latency: q.latency,
        loss: q.loss,
        probes: {},
      };
    }
    const s = derived.tunnels.get(tunnelId);
    return {
      labels,
      rx: zeroGaps(s?.rx ?? []),
      tx: zeroGaps(s?.tx ?? []),
      latency: s?.latency ?? [],
      loss: s?.loss ?? [],
      probes: probeHistory(samples, tunnelId),
    };
  }, [derived, samples, span, tunnelId]);

  const height = isMobile ? 130 : 170;
  const probeEntries = Object.entries(view.probes) as [string, (number | null)[]][];
  const latencyLines =
    probeEntries.length > 0
      ? probeEntries.slice(0, 3).map(([proto, values]) => ({ name: proto.toUpperCase(), values }))
      : [{ name: t('pages.relay.charts.latency'), values: view.latency }];
  const lineColors = [token.colorPrimary, token.colorWarning, token.colorSuccess];
  const enough = derived.times.length >= 2;

  return (
    <Card
      size="small"
      className="relay-card relay-charts-card"
      title={t('pages.relay.charts.title')}
      extra={
        <Space wrap size={8}>
          <Select
            size="small"
            aria-label={t('pages.relay.charts.tunnel')}
            style={{ minWidth: isMobile ? 110 : 150 }}
            value={tunnelId}
            onChange={setSelected}
            options={[
              { value: 'all', label: t('pages.relay.charts.allTunnels') },
              ...tunnels.map((x) => ({ value: x.id, label: x.name })),
            ]}
          />
          <Segmented
            size="small"
            value={span}
            onChange={(v) => setSpan(v as TunnelHistorySpan)}
            options={[
              { value: '5m', label: t('pages.relay.charts.span5m') },
              { value: '1h', label: t('pages.relay.charts.span1h') },
            ]}
          />
        </Space>
      }
    >
      <div className="relay-charts">
        <div>
          <div className="relay-chart-head">
            <span>{t('pages.relay.charts.throughput')}</span>
            <span className="relay-chart-now">
              {`↓ ${SizeFormatter.speedFormat(lastValue(view.rx))} · ↑ ${SizeFormatter.speedFormat(lastValue(view.tx))}`}
            </span>
          </div>
          {enough ? (
            <Sparkline
              data={view.rx}
              data2={view.tx}
              labels={view.labels}
              height={height}
              stroke={token.colorPrimary}
              stroke2={token.colorTextTertiary}
              name1={t('pages.relay.charts.in')}
              name2={t('pages.relay.charts.out')}
              fillOpacity={0.2}
              showTooltip
              showLegend={false}
              valueMax={null}
              yFormatter={SizeFormatter.speedFormat}
              maxPoints={200}
            />
          ) : (
            <div className="relay-chart-empty">{t('pages.relay.charts.collecting')}</div>
          )}
        </div>
        <div>
          <div className="relay-chart-head">
            <span>{t('pages.relay.charts.latency')}</span>
            <span className="relay-chart-now">
              {latencyLines
                .map((l) => (probeEntries.length ? `${l.name} ` : '') + ms(lastValue(l.values)))
                .join(' · ')}
            </span>
          </div>
          {enough ? (
            <Sparkline
              data={holdGaps(latencyLines[0].values)}
              data2={latencyLines[1] ? holdGaps(latencyLines[1].values) : undefined}
              data3={latencyLines[2] ? holdGaps(latencyLines[2].values) : undefined}
              name1={latencyLines[0].name}
              name2={latencyLines[1]?.name}
              name3={latencyLines[2]?.name}
              stroke={lineColors[0]}
              stroke2={lineColors[1]}
              stroke3={lineColors[2]}
              labels={view.labels}
              height={height}
              fillOpacity={latencyLines.length > 1 ? 0 : 0.18}
              showTooltip
              showLegend={false}
              valueMax={null}
              yFormatter={ms}
              maxPoints={200}
            />
          ) : (
            <div className="relay-chart-empty">{t('pages.relay.charts.collecting')}</div>
          )}
        </div>
        <div>
          <div className="relay-chart-head">
            <span>{t('pages.relay.charts.loss')}</span>
            <span className="relay-chart-now">{pct(lastValue(view.loss))}</span>
          </div>
          {enough ? (
            <Sparkline
              data={holdGaps(view.loss)}
              labels={view.labels}
              height={height}
              stroke={token.colorError}
              name1={t('pages.relay.charts.loss')}
              fillOpacity={0.15}
              showTooltip
              showLegend={false}
              valueMin={0}
              valueMax={null}
              yFormatter={pct}
              maxPoints={200}
            />
          ) : (
            <div className="relay-chart-empty">{t('pages.relay.charts.collecting')}</div>
          )}
        </div>
      </div>
    </Card>
  );
}
