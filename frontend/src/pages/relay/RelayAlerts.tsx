import { useTranslation } from 'react-i18next';
import { Badge, Card, Empty, List, Typography, theme } from 'antd';
import { CheckCircleOutlined } from '@ant-design/icons';

import type { TunnelStateChange, TunnelView } from '@/generated/types';
import type { Status } from '@/models/status';
import { USAGE_WARN_PERCENT } from '@/models/status';
import { TimeFormatter } from '@/utils';
import {
  failingPaths,
  healthOfState,
  pathSummary,
  healthPalette,
  recentChanges,
  tunnelAlerts,
  type AlertLevel,
} from './relayModel';

interface RelayAlertsProps {
  tunnels: TunnelView[];
  changes: TunnelStateChange[];
  status: Status;
  now: number;
  onSelectTunnel: (id: number) => void;
}

export default function RelayAlerts({
  tunnels,
  changes,
  status,
  now,
  onSelectTunnel,
}: RelayAlertsProps) {
  const { t, i18n } = useTranslation();
  // The panel stays left to right; a sentence in Persian or Arabic still reads in its own order.
  const dir = i18n.dir();
  const { token } = theme.useToken();
  const palette = healthPalette(token);
  const levelColor: Record<AlertLevel, string> = {
    error: token.colorError,
    warning: token.colorWarning,
    info: token.colorInfo,
  };
  const ago = (ms: number) =>
    t('pages.relay.alerts.ago', {
      time: TimeFormatter.formatSecond(Math.max(0, (now - ms) / 1000)),
    });

  const system = [
    { name: t('pages.index.cpu'), value: status.cpu.percent },
    { name: t('pages.index.memory'), value: status.mem.percent },
    { name: t('pages.index.storage'), value: status.disk.percent },
  ].filter((m) => m.value >= USAGE_WARN_PERCENT);

  const alerts = tunnelAlerts(tunnels);
  const names = new Map(tunnels.map((x) => [x.id, x.name]));
  const recent = recentChanges(changes, 8);

  const alertText = (a: (typeof alerts)[number]) => {
    const st = a.tunnel.status;
    if (a.health === 'degraded' && failingPaths(st).length > 0)
      return t('pages.relay.alerts.paths', {
        name: a.tunnel.name,
        paths: pathSummary(st, (state) => t(`pages.tunnels.states.${state}`)),
      });
    if (a.health === 'degraded')
      return t('pages.relay.alerts.degraded', {
        name: a.tunnel.name,
        latency: (st?.latencyMs ?? 0).toFixed(0),
        loss: (st?.loss ?? 0).toFixed(0),
      });
    if (a.health === 'down') return t('pages.relay.alerts.down', { name: a.tunnel.name });
    return t('pages.relay.alerts.connecting', { name: a.tunnel.name });
  };

  const quiet = alerts.length === 0 && system.length === 0;

  return (
    <Card
      size="small"
      className="relay-card relay-alerts relay-alerts-card"
      title={t('pages.relay.alerts.title')}
    >
      {quiet ? (
        <div className="relay-alerts-ok" role="status" dir={dir}>
          <CheckCircleOutlined aria-hidden />
          {t('pages.relay.alerts.allGood')}
        </div>
      ) : (
        <List
          size="small"
          dataSource={[
            ...system.map((m) => ({
              key: m.name,
              level: 'warning' as AlertLevel,
              text: t('pages.relay.alerts.system', { name: m.name, value: m.value.toFixed(0) }),
              detail: undefined,
              id: 0,
            })),
            ...alerts.map((a) => ({
              key: a.key,
              level: a.level,
              text: alertText(a),
              detail: a.tunnel.status?.error,
              id: a.tunnel.id,
            })),
          ]}
          renderItem={(item) => (
            <List.Item
              role="alert"
              onClick={item.id ? () => onSelectTunnel(item.id) : undefined}
              style={item.id ? { cursor: 'pointer' } : undefined}
            >
              <div className="relay-alert-row">
                <Badge color={levelColor[item.level]} />
                <span className="relay-alert-text" dir={dir}>
                  {item.text}
                  {/* The error comes from the system in English: its own line keeps both readable. */}
                  {item.detail && (
                    <span className="relay-alert-detail" dir="ltr">
                      {item.detail}
                    </span>
                  )}
                </span>
              </div>
            </List.Item>
          )}
        />
      )}
      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
        {t('pages.relay.alerts.changes')}
      </Typography.Text>
      {recent.length === 0 ? (
        <Empty
          image={Empty.PRESENTED_IMAGE_SIMPLE}
          description={t('pages.relay.alerts.noChanges')}
        />
      ) : (
        <List
          size="small"
          dataSource={recent}
          renderItem={(c) => (
            <List.Item>
              <div className="relay-alert-row">
                <Badge color={palette[healthOfState(true, c.to)]} />
                <span className="relay-alert-text" dir={dir}>
                  {t('pages.relay.alerts.changed', {
                    name: names.get(c.id) ?? `#${c.id}`,
                    from: t(`pages.tunnels.states.${c.from}`),
                    to: t(`pages.tunnels.states.${c.to}`),
                  })}
                </span>
                {now > 0 && (
                  <span className="relay-alert-time" dir={dir}>
                    {ago(c.t)}
                  </span>
                )}
              </div>
            </List.Item>
          )}
        />
      )}
    </Card>
  );
}
