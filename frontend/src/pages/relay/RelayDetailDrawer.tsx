import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Alert,
  Badge,
  Button,
  Descriptions,
  Drawer,
  List,
  Space,
  Switch,
  Table,
  Tag,
  Typography,
  theme,
} from 'antd';
import { EditOutlined, RightOutlined, ShareAltOutlined } from '@ant-design/icons';

import { Sparkline } from '@/components/viz';
import type { TunnelGroupView, TunnelHistorySample, TunnelView } from '@/generated/types';
import { SizeFormatter, TimeFormatter } from '@/utils';
import { kindLabel } from '@/pages/tunnels/tunnelInfo';
import type { Rate } from './RelayTopology';
import {
  buildTopology,
  deriveHistory,
  edgeLabel,
  healthOf,
  healthPalette,
  localGroups,
  portMap,
  protocolProbes,
  zeroGaps,
} from './relayModel';

export type RelaySelection = { type: 'tunnel'; id: number } | { type: 'peer'; key: string } | null;

interface RelayDetailDrawerProps {
  selection: RelaySelection;
  tunnels: TunnelView[];
  groups: TunnelGroupView[];
  samples: TunnelHistorySample[];
  now: number;
  rates: Map<number, Rate>;
  isMobile: boolean;
  onClose: () => void;
  onSelect: (selection: RelaySelection) => void;
  onEdit: (tunnel: TunnelView) => void;
  onToggle: (tunnel: TunnelView, enable: boolean) => void;
  onPairing: (tunnel: TunnelView) => void;
}

export default function RelayDetailDrawer({
  selection,
  tunnels,
  groups,
  samples,
  now,
  rates,
  isMobile,
  onClose,
  onSelect,
  onEdit,
  onToggle,
  onPairing,
}: RelayDetailDrawerProps) {
  const { t } = useTranslation();
  const { token } = theme.useToken();
  const palette = healthPalette(token);
  const derived = useMemo(() => deriveHistory(samples), [samples]);

  const tunnel =
    selection?.type === 'tunnel' ? tunnels.find((x) => x.id === selection.id) : undefined;
  const peer =
    selection?.type === 'peer'
      ? buildTopology(tunnels, groups).peers.find((p) => p.key === selection.key)
      : undefined;
  const open = !!tunnel || !!peer;

  const stateBadge = (x: TunnelView) => {
    const h = healthOf(x);
    return <Badge color={palette[h]} text={t(`pages.tunnels.states.${h}`)} />;
  };
  const rateText = (id: number) => {
    const r = rates.get(id);
    return r ? `↓ ${SizeFormatter.speedFormat(r.rx)} · ↑ ${SizeFormatter.speedFormat(r.tx)}` : '-';
  };

  let title = '';
  let body = null;
  if (tunnel) {
    title = tunnel.name;
    const st = tunnel.status;
    const s = tunnel.settings;
    const series = derived.tunnels.get(tunnel.id);
    const probes = protocolProbes(st);
    const ports = portMap([tunnel], []);
    const inGroups = localGroups(groups).filter(
      (g) => g.members.includes(tunnel.id) || (g.backups ?? []).includes(tunnel.id),
    );
    const since = st?.since && now > st.since ? (now - st.since) / 1000 : 0;
    body = (
      <Space orientation="vertical" size={16} style={{ width: '100%' }}>
        {st?.error && <Alert type="error" showIcon title={st.error} />}
        <Descriptions size="small" column={1} bordered>
          <Descriptions.Item label={t('pages.tunnels.state')}>
            <Space size={8} wrap>
              {stateBadge(tunnel)}
              {since > 0 && (
                <Typography.Text type="secondary">
                  {t('pages.relay.detail.for', { time: TimeFormatter.formatSecond(since) })}
                </Typography.Text>
              )}
            </Space>
          </Descriptions.Item>
          <Descriptions.Item label={t('pages.tunnels.kind')}>
            <Space size={4} wrap>
              <Tag>{kindLabel(tunnel.kind)}</Tag>
              <Tag>{edgeLabel(tunnel)}</Tag>
              <Tag color={tunnel.role === 'client' ? 'blue' : 'purple'}>
                {tunnel.role === 'client'
                  ? t('pages.tunnels.roleClient')
                  : t('pages.tunnels.roleServer')}
              </Tag>
            </Space>
          </Descriptions.Item>
          <Descriptions.Item label={t('pages.relay.detail.peer')}>
            <Typography.Text code>{st?.peer || s.remoteAddr || '-'}</Typography.Text>
          </Descriptions.Item>
          {(s.localIp || s.peerIp) && (
            <Descriptions.Item label={t('pages.relay.detail.addresses')}>
              <Typography.Text code>{`${s.localIp ?? '-'} ⇄ ${s.peerIp ?? '-'}`}</Typography.Text>
            </Descriptions.Item>
          )}
          {!!s.port && (
            <Descriptions.Item label={t('pages.relay.detail.port')}>{s.port}</Descriptions.Item>
          )}
          {!!s.mtu && <Descriptions.Item label="MTU">{s.mtu}</Descriptions.Item>}
          <Descriptions.Item label={t('pages.tunnels.quality')}>
            {st && st.latencyMs > 0
              ? `${st.latencyMs.toFixed(1)} ms · ${st.loss.toFixed(1)}%`
              : '-'}
          </Descriptions.Item>
          <Descriptions.Item label={t('pages.relay.detail.rate')}>
            {rateText(tunnel.id)}
          </Descriptions.Item>
          <Descriptions.Item label={t('pages.tunnels.traffic')}>
            {st
              ? `↓ ${SizeFormatter.sizeFormat(st.rxBytes)} · ↑ ${SizeFormatter.sizeFormat(st.txBytes)}`
              : '-'}
          </Descriptions.Item>
          {inGroups.length > 0 && (
            <Descriptions.Item label={t('pages.relay.detail.groups')}>
              {inGroups.map((g) => (
                <Tag key={g.id}>{g.name}</Tag>
              ))}
            </Descriptions.Item>
          )}
        </Descriptions>

        {probes.length > 0 && (
          <Table
            size="small"
            pagination={false}
            rowKey="proto"
            dataSource={probes}
            columns={[
              {
                title: t('pages.relay.detail.probe'),
                key: 'proto',
                render: (_, p) => p.proto.toUpperCase(),
              },
              {
                title: 'RTT',
                key: 'rtt',
                render: (_, p) => (p.rttMs == null ? '-' : `${p.rttMs.toFixed(1)} ms`),
              },
              {
                title: t('pages.relay.charts.loss'),
                key: 'loss',
                render: (_, p) => (p.loss == null ? '-' : `${p.loss.toFixed(1)}%`),
              },
            ]}
          />
        )}

        {series && derived.times.length >= 2 && (
          <div>
            <div className="relay-chart-head">
              <span>{t('pages.relay.charts.throughput')}</span>
              <span>{t('pages.relay.charts.span5m')}</span>
            </div>
            <Sparkline
              data={zeroGaps(series.rx)}
              data2={zeroGaps(series.tx)}
              height={110}
              stroke={token.colorPrimary}
              stroke2={token.colorTextTertiary}
              name1={t('pages.relay.charts.in')}
              name2={t('pages.relay.charts.out')}
              showTooltip
              showLegend={false}
              valueMax={null}
              yFormatter={SizeFormatter.speedFormat}
              fillOpacity={0.2}
            />
          </div>
        )}

        {ports.length > 0 && (
          <List
            size="small"
            header={t('pages.relay.ports.title')}
            dataSource={ports}
            renderItem={(p) => (
              <List.Item>
                <Typography.Text code>{p.listen || p.proto.toUpperCase()}</Typography.Text>
                <span>{`${p.proto === 'both' ? 'TCP+UDP' : p.proto.toUpperCase()} → ${p.target}`}</span>
              </List.Item>
            )}
          />
        )}
      </Space>
    );
  } else if (peer) {
    title = peer.host || peer.tunnels[0].name;
    body = (
      <List
        size="small"
        header={t('pages.relay.detail.tunnelsTo')}
        dataSource={peer.tunnels}
        renderItem={(x) => (
          <List.Item
            style={{ cursor: 'pointer' }}
            onClick={() => onSelect({ type: 'tunnel', id: x.id })}
            extra={<RightOutlined aria-hidden />}
          >
            <List.Item.Meta
              title={
                <Space size={8} wrap>
                  <span>{x.name}</span>
                  <Tag>{edgeLabel(x)}</Tag>
                </Space>
              }
              description={
                <Space size={12} wrap>
                  {stateBadge(x)}
                  <span>{rateText(x.id)}</span>
                </Space>
              }
            />
          </List.Item>
        )}
      />
    );
  }

  return (
    <Drawer
      open={open}
      onClose={onClose}
      title={title}
      size={isMobile ? '100%' : 480}
      destroyOnHidden
      extra={
        tunnel && (
          <Space size={8}>
            <Switch
              size="small"
              checked={tunnel.enable}
              aria-label={t('enable')}
              onChange={(v) => onToggle(tunnel, v)}
            />
            <Button
              size="small"
              icon={<ShareAltOutlined aria-hidden />}
              aria-label={t('pages.tunnels.pairingCode')}
              onClick={() => onPairing(tunnel)}
            />
            <Button size="small" icon={<EditOutlined aria-hidden />} onClick={() => onEdit(tunnel)}>
              {t('edit')}
            </Button>
          </Space>
        )
      }
    >
      {body}
    </Drawer>
  );
}
