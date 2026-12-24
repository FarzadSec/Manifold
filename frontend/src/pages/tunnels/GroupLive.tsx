import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Alert,
  Button,
  Dropdown,
  Flex,
  Popconfirm,
  Progress,
  Space,
  Table,
  Tag,
  Tooltip,
  Typography,
} from 'antd';
import { MoreOutlined } from '@ant-design/icons';

import type {
  GroupMemberPath,
  GroupMemberStatus,
  TunnelGroupLive,
  TunnelGroupView,
} from '@/generated/types';
import { IntlUtil, SizeFormatter } from '@/utils';
import { ratesBetween, unlikeMTUs, type MemberRate } from './groupMembers';
import { forwardText, noteKey } from './portList';

interface GroupLiveProps {
  group: TunnelGroupView;
  live: TunnelGroupLive;
  // nameOf finds this panel's name of a tunnel; a relay's ids are its own, its pair ids are shared.
  nameOf: (member: { tunnelId: number; pairId: string; name: string }) => string;
  // onDrain empties a member of the group or takes it back; the member is this panel's tunnel id.
  onDrain: (pairId: string, tunnelId: number, drain: boolean, cut: boolean) => void;
}

const REASON_COLORS: Record<string, string> = {
  carrying: 'success',
  standby: 'default',
  recovering: 'processing',
  connecting: 'processing',
  degraded: 'warning',
  silent: 'warning',
  lastResort: 'warning',
  draining: 'purple',
  down: 'error',
  error: 'error',
  unfit: 'error',
  disabled: 'default',
};

function PathState({ path }: { path: GroupMemberPath }) {
  const { t } = useTranslation();
  const proto = path.proto.toUpperCase();
  const answers = path.state === 'up' || path.state === 'degraded';
  const until =
    path.reason === 'recovering' && path.until
      ? ` ${t('pages.tunnels.groups.until', { time: IntlUtil.formatDate(path.until) })}`
      : '';
  return (
    <Flex align="center" gap={6} wrap>
      <Tooltip title={`${t(`pages.tunnels.groups.reasonHint.${path.reason}`)}${until}`}>
        <Tag color={REASON_COLORS[path.reason]} style={{ marginInlineEnd: 0 }}>
          {proto} · {t(`pages.tunnels.groups.reason.${path.reason}`)}
        </Tag>
      </Tooltip>
      {answers && (
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          <bdi dir="ltr">{`${path.latencyMs.toFixed(0)} ms · ${path.loss.toFixed(0)}%`}</bdi>
        </Typography.Text>
      )}
    </Flex>
  );
}

function Share({ percent, label }: { percent: number; label: string }) {
  return (
    <Flex vertical style={{ minWidth: 110 }}>
      <Typography.Text style={{ fontSize: 12 }}>
        <bdi dir="ltr">{label}</bdi>
      </Typography.Text>
      <Progress
        percent={Math.round(percent)}
        size="small"
        status="normal"
        aria-label={label}
        style={{ marginBottom: 0 }}
      />
    </Flex>
  );
}

const percentOf = (part: number, whole: number) => (whole > 0 ? (100 * part) / whole : 0);

function useMemberRates(live: TunnelGroupLive): Record<number, MemberRate> {
  const last = useRef<{ at: number; members: GroupMemberStatus[] } | null>(null);
  const [rates, setRates] = useState<Record<number, MemberRate>>({});
  useEffect(() => {
    const now = Date.now();
    if (last.current) {
      setRates(ratesBetween(last.current.members, live.members, (now - last.current.at) / 1000));
    }
    last.current = { at: now, members: live.members };
  }, [live]);
  return rates;
}

// GroupLive is how a group runs now, as the server that runs it decides: each tunnel's state per
// protocol, why it is or is not used, its share, and the last switches.
export default function GroupLive({ group, live, nameOf, onDrain }: GroupLiveProps) {
  const { t } = useTranslation();
  const rates = useMemberRates(live);
  const connections = live.members.reduce((n, m) => n + m.traffic.connections, 0);
  const moving = live.members.reduce((n, m) => {
    const r = rates[m.tunnelId];
    return n + (r ? r.up + r.down : 0);
  }, 0);
  const narrow = unlikeMTUs(live.members, group.forwards);
  const byId = new Map(live.members.map((m) => [m.tunnelId, m]));
  const named = (id: number) => {
    const m = byId.get(id);
    return m ? nameOf(m) : `#${id}`;
  };
  const list = (ids: number[]) => (ids.length ? ids.map(named).join(', ') : '-');

  // The row sits in a table wider than a phone: its text wraps to the screen, not to the table.
  return (
    <Flex vertical gap={12} style={{ whiteSpace: 'normal', maxWidth: 'calc(100vw - 88px)' }}>
      {live.error && <Alert type="error" showIcon title={live.error} />}
      {narrow > 0 && (
        <Alert
          type="warning"
          showIcon
          title={t('pages.tunnels.groups.unlikeMtu', { mtu: narrow })}
        />
      )}
      <Table<GroupMemberStatus>
        rowKey="tunnelId"
        size="small"
        pagination={false}
        scroll={{ x: 'max-content' }}
        dataSource={live.members}
        columns={[
          {
            title: t('pages.tunnels.groups.members'),
            key: 'name',
            render: (_v, m) => (
              <Space size={4} wrap>
                <Typography.Text strong>{nameOf(m)}</Typography.Text>
                {m.backup && <Tag>{t('pages.tunnels.groups.backup')}</Tag>}
                {m.mtu > 0 && (
                  <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                    <bdi dir="ltr">MTU {m.mtu}</bdi>
                  </Typography.Text>
                )}
              </Space>
            ),
          },
          {
            title: t('pages.tunnels.groups.now'),
            key: 'now',
            render: (_v, m) => (
              <Flex vertical gap={4}>
                {m.protocols.map((p) => (
                  <PathState key={p.proto} path={p} />
                ))}
              </Flex>
            ),
          },
          {
            title: t('pages.tunnels.groups.newShare'),
            key: 'share',
            render: (_v, m) => (
              <Flex vertical gap={4}>
                {m.protocols.map((p) => (
                  <Typography.Text key={p.proto} style={{ fontSize: 12 }}>
                    <bdi dir="ltr">{`${p.proto.toUpperCase()} ${p.share.toFixed(0)}%`}</bdi>
                  </Typography.Text>
                ))}
              </Flex>
            ),
          },
          {
            title: t('pages.tunnels.connections'),
            key: 'connections',
            render: (_v, m) => (
              <Share
                percent={percentOf(m.traffic.connections, connections)}
                label={`${m.traffic.connections}`}
              />
            ),
          },
          {
            title: t('pages.tunnels.traffic'),
            key: 'traffic',
            render: (_v, m) => {
              const r = rates[m.tunnelId];
              const total = `↑ ${SizeFormatter.sizeFormat(m.traffic.upBytes)} · ↓ ${SizeFormatter.sizeFormat(m.traffic.downBytes)}`;
              return (
                <Tooltip title={<bdi dir="ltr">{total}</bdi>}>
                  <span>
                    <Share
                      percent={r ? percentOf(r.up + r.down, moving) : 0}
                      label={
                        r
                          ? `↑ ${SizeFormatter.sizeFormat(r.up)}/s · ↓ ${SizeFormatter.sizeFormat(r.down)}/s`
                          : '-'
                      }
                    />
                  </span>
                </Tooltip>
              );
            },
          },
          {
            key: 'actions',
            render: (_v, m) =>
              m.draining ? (
                <Space wrap>
                  <Button size="small" onClick={() => onDrain(m.pairId, m.tunnelId, false, false)}>
                    {t('pages.tunnels.groups.undrain')}
                  </Button>
                  {m.traffic.connections > 0 && (
                    <Popconfirm
                      title={t('pages.tunnels.groups.cutConfirm', {
                        count: m.traffic.connections,
                      })}
                      onConfirm={() => onDrain(m.pairId, m.tunnelId, true, true)}
                    >
                      <Button size="small" danger>
                        {t('pages.tunnels.groups.cut')}
                      </Button>
                    </Popconfirm>
                  )}
                </Space>
              ) : (
                <Dropdown
                  trigger={['click']}
                  menu={{
                    items: [
                      {
                        key: 'drain',
                        label: t('pages.tunnels.groups.drain'),
                        onClick: () => onDrain(m.pairId, m.tunnelId, true, false),
                      },
                    ],
                  }}
                >
                  <Button
                    type="text"
                    size="small"
                    aria-label={t('pages.tunnels.groups.memberActions', { name: nameOf(m) })}
                    icon={<MoreOutlined aria-hidden />}
                  />
                </Dropdown>
              ),
          },
        ]}
      />
      {live.ports.length > 0 && (
        <Flex gap={16} wrap>
          {live.ports.map((p) => (
            <Typography.Text key={noteKey(p)} type="secondary" style={{ fontSize: 12 }}>
              <bdi dir="ltr">{forwardText(p)}</bdi>:{' '}
              {t('pages.tunnels.groups.portUse', { count: p.connections })} ·{' '}
              <bdi dir="ltr">{`↑ ${SizeFormatter.sizeFormat(p.upBytes)} · ↓ ${SizeFormatter.sizeFormat(p.downBytes)}`}</bdi>
            </Typography.Text>
          ))}
        </Flex>
      )}
      <div>
        <Typography.Text strong>{t('pages.tunnels.groups.switches')}</Typography.Text>
        {live.switches.length === 0 ? (
          <Typography.Paragraph type="secondary">
            {t('pages.tunnels.groups.noSwitches')}
          </Typography.Paragraph>
        ) : (
          <ul style={{ margin: 0, paddingInlineStart: 18, maxHeight: 180, overflowY: 'auto' }}>
            {live.switches.map((s, i) => (
              <li key={`${s.t}-${s.proto}-${i}`}>
                <Typography.Text type="secondary">
                  <bdi dir="ltr">{IntlUtil.formatDate(s.t)}</bdi>
                </Typography.Text>{' '}
                <bdi dir="ltr">{s.proto.toUpperCase()}</bdi>:{' '}
                {t('pages.tunnels.groups.switched', { from: list(s.from), to: list(s.to) })}{' '}
                <Typography.Text type="secondary">
                  {t(`pages.tunnels.groups.why.${s.why}`, {
                    tunnel: s.tunnel ? named(s.tunnel) : '',
                  })}
                </Typography.Text>
              </li>
            ))}
          </ul>
        )}
      </div>
    </Flex>
  );
}
