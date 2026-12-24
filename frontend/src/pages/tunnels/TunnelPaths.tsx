import { useTranslation } from 'react-i18next';
import { Space, Tag, Tooltip, Typography } from 'antd';

import { useRelayEndsQuery } from '@/api/queries/useTunnelsQuery';
import type { PathStatus, TunnelStatus, TunnelView } from '@/generated/types';
import { mapsPorts } from './protocols';
import { STATE_COLORS } from './tunnelInfo';

const TAG_COLORS: Record<string, string> = {
  up: 'success',
  degraded: 'warning',
  down: 'error',
  connecting: 'processing',
};

const SPARK_W = 48;
const SPARK_H = 14;

// RTT over the probe window, scaled to its own peak; a lost echo is a red tick on the baseline.
function Sparkline({ samples, state }: { samples: number[]; state: string }) {
  if (samples.length < 2) return null;
  const peak = Math.max(...samples, 1);
  const step = SPARK_W / (samples.length - 1);
  const points = samples
    .map((v, i) =>
      v < 0
        ? null
        : `${(i * step).toFixed(1)},${(SPARK_H - 1 - (v / peak) * (SPARK_H - 2)).toFixed(1)}`,
    )
    .filter((p): p is string => p !== null)
    .join(' ');
  return (
    <svg width={SPARK_W} height={SPARK_H} aria-hidden style={{ verticalAlign: 'middle' }}>
      <polyline
        points={points}
        fill="none"
        stroke={STATE_COLORS[state] ?? '#8c8c8c'}
        strokeWidth={1.2}
      />
      {samples.map((v, i) =>
        v < 0 ? (
          <line
            key={i}
            x1={i * step}
            x2={i * step}
            y1={SPARK_H - 4}
            y2={SPARK_H}
            stroke="#ff4d4f"
            strokeWidth={1.2}
          />
        ) : null,
      )}
    </svg>
  );
}

function PathTag({ path, spark }: { path: PathStatus; spark: boolean }) {
  const { t } = useTranslation();
  const proto = path.proto.toUpperCase();
  const measured = path.state === 'up' || path.state === 'degraded';
  const label = measured
    ? `${proto} ${path.latencyMs.toFixed(0)} ms`
    : `${proto} ${t(`pages.tunnels.states.${path.state}`)}`;
  return (
    <Tooltip
      title={`${proto}: ${t(`pages.tunnels.states.${path.state}`)} · ${t('pages.tunnels.pathLoss', { loss: path.loss.toFixed(0) })}`}
    >
      <Space size={2}>
        <Tag color={TAG_COLORS[path.state] ?? 'default'} style={{ marginInlineEnd: 0 }}>
          {label}
        </Tag>
        {spark && <Sparkline samples={path.samples ?? []} state={path.state} />}
      </Space>
    </Tooltip>
  );
}

// PathTags shows each probed protocol of an end, or its one measurement when it has no paths.
export function PathTags({
  status,
  spark = true,
}: {
  status?: TunnelStatus | null;
  spark?: boolean;
}) {
  const paths = status?.paths ?? [];
  if (paths.length === 0) {
    return (
      <>
        {status && status.latencyMs > 0
          ? `${status.latencyMs.toFixed(0)} ms · ${status.loss.toFixed(0)}%`
          : '-'}
      </>
    );
  }
  return (
    <Space size={4} wrap>
      {paths.map((p) => (
        <PathTag key={p.proto} path={p} spark={spark} />
      ))}
    </Space>
  );
}

// The client end of a reverse tunnel has no path of its own to measure: what crosses the
// tunnel is measured on the relay, read from there when this panel manages it.
function RelayMeasured({ tunnel }: { tunnel: TunnelView }) {
  const { t } = useTranslation();
  const ends = useRelayEndsQuery(tunnel.relayId);
  const relayEnd = ends.data?.find((e) => e.pairId === tunnel.pairId);
  if (!relayEnd?.status?.paths?.length) {
    return <Typography.Text type="secondary">{t('pages.tunnels.measuredOnRelay')}</Typography.Text>;
  }
  return (
    <Space orientation="vertical" size={0}>
      <PathTags status={relayEnd.status} />
      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
        {t('pages.tunnels.relayMeasured')}
      </Typography.Text>
    </Space>
  );
}

export function TunnelQuality({ tunnel, spark = true }: { tunnel: TunnelView; spark?: boolean }) {
  const { t } = useTranslation();
  if (mapsPorts(tunnel) && tunnel.role === 'client' && tunnel.enable) {
    if (tunnel.relayId > 0) return <RelayMeasured tunnel={tunnel} />;
    return <Typography.Text type="secondary">{t('pages.tunnels.measuredOnRelay')}</Typography.Text>;
  }
  return <PathTags status={tunnel.status} spark={spark} />;
}
