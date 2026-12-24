import { useMemo, useState } from 'react';
import type { CSSProperties } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Card, Empty, Flex, Select, Table, Tag } from 'antd';
import type { TableColumnType } from 'antd';

import { useLiveHistory, useLiveRequest, useLiveSpeeds } from '@/api/liveSpeeds';
import { useAccess } from '@/api/queries/useAccess';
import { useNodesQuery } from '@/api/queries/useNodesQuery';
import { useSlimInbounds } from '@/api/queries/useSlimInbounds';
import Rate from '@/components/live/Rate';
import TrendLine from '@/components/live/TrendLine';
import { Sparkline } from '@/components/viz';
import { useMediaQuery } from '@/hooks/useMediaQuery';
import { useBrandPalette } from '@/hooks/useTheme';
import { protocolName } from '@/lib/protocolNames';
import PageShell from '@/pages/access/PageShell';
import { SizeFormatter } from '@/utils';
import { engineOf, filterInbounds, liveRows, toLiveInbounds, totalsOf } from './liveRows';
import type { LiveRow } from './liveRows';
import './LiveTrafficPage.css';

const HISTORY_SLOTS = 60;
const TOP_USERS = 10;

function Share({ value }: { value: number }) {
  const percent = Math.round(value * 100);
  return (
    <div className="live-share">
      <div className="live-share-track">
        <div
          className="live-share-fill"
          style={{ width: `${Math.max(value * 100, value > 0 ? 2 : 0)}%` }}
        />
      </div>
      <bdi dir="ltr">{value > 0 && percent === 0 ? '<1%' : `${percent}%`}</bdi>
    </div>
  );
}

export default function LiveTrafficPage() {
  const { t } = useTranslation();
  const { isMobile } = useMediaQuery();
  const { can } = useAccess();
  const palette = useBrandPalette();
  const [protocol, setProtocol] = useState('');
  const [nodeId, setNodeId] = useState<number | null>(null);
  const slim = useSlimInbounds();
  const { nodes } = useNodesQuery();
  const readsUsers = can('users:read');

  useLiveRequest({
    inbounds: true,
    top: readsUsers ? TOP_USERS : 0,
    engine: engineOf(protocol),
    nodeId: nodeId ?? undefined,
  });
  const live = useLiveSpeeds();
  const history = useLiveHistory();

  const inbounds = useMemo(() => toLiveInbounds(slim.data ?? []), [slim.data]);
  const listed = useMemo(
    () => filterInbounds(inbounds, { protocol, nodeId }),
    [inbounds, protocol, nodeId],
  );
  const rows = useMemo(() => liveRows(listed, history), [listed, history]);
  const totals = useMemo(() => totalsOf(listed, history), [listed, history]);
  const now = totals.at(-1) ?? { up: 0, down: 0 };
  const moving = rows.filter((row) => row.speed.up + row.speed.down > 0).length;

  const nodeName = (id: number) =>
    id === 0
      ? t('pages.clients.filters.localPanel')
      : nodes.find((node) => node.id === id)?.name || `#${id}`;
  const protocols = [...new Set(inbounds.map((row) => row.protocol))].sort();
  const nodeIds = [...new Set(inbounds.map((row) => row.nodeId))].sort((a, b) => a - b);

  const name = (row: LiveRow) => (
    <div className="live-name">
      <strong>{row.name}</strong>
      <Tag>{protocolName(row.protocol)}</Tag>
      <span className="live-place">
        <bdi dir="ltr">{row.port}</bdi>
        {nodeIds.length > 1 && ` · ${nodeName(row.nodeId)}`}
        {!row.enabled && ` · ${t('disabled')}`}
      </span>
    </div>
  );
  const idle = (row: LiveRow) => row.speed.up + row.speed.down === 0;
  const trend = (row: LiveRow) => (
    <TrendLine values={row.trend} slots={HISTORY_SLOTS} label={t('pages.live.trend')} />
  );

  const columns: TableColumnType<LiveRow>[] = [
    {
      title: t('pages.live.inbound'),
      key: 'name',
      render: (_, row) => name(row),
      sorter: (a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }),
    },
    { title: t('pages.live.trend'), key: 'trend', width: 170, render: (_, row) => trend(row) },
    {
      title: t('pages.index.download'),
      key: 'down',
      width: 135,
      render: (_, row) =>
        idle(row) ? t('pages.live.idle') : <Rate direction="down" value={row.speed.down} />,
      sorter: (a, b) => a.speed.down - b.speed.down,
    },
    {
      title: t('pages.index.upload'),
      key: 'up',
      width: 135,
      render: (_, row) => (idle(row) ? null : <Rate direction="up" value={row.speed.up} />),
      sorter: (a, b) => a.speed.up - b.speed.up,
    },
    {
      title: t('pages.live.share'),
      key: 'share',
      width: 150,
      render: (_, row) => (idle(row) ? null : <Share value={row.share} />),
      sorter: (a, b) => a.share - b.share,
    },
  ];

  const empty = (
    <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t('pages.live.noInbounds')} />
  );
  const colors = { '--live-down': palette.series[0], '--live-up': palette.series[1] };

  return (
    <PageShell className="live-traffic-page">
      <Flex vertical gap={16} className="live-page" style={colors as CSSProperties}>
        <Flex wrap justify="space-between" align="end" gap={12} className="live-head">
          <div>
            <h1>{t('menu.live')}</h1>
            <p>{t('pages.live.subtitle')}</p>
          </div>
          <div className="live-filters">
            <Select
              value={protocol}
              aria-label={t('protocol')}
              onChange={setProtocol}
              options={[
                { value: '', label: t('pages.live.allProtocols') },
                ...protocols.map((p) => ({ value: p, label: protocolName(p) })),
              ]}
            />
            {nodeIds.length > 1 && (
              <Select
                value={nodeId ?? -1}
                aria-label={t('menu.nodes')}
                onChange={(value: number) => setNodeId(value < 0 ? null : value)}
                options={[
                  { value: -1, label: t('pages.live.allServers') },
                  ...nodeIds.map((id) => ({ value: id, label: nodeName(id) })),
                ]}
              />
            )}
          </div>
        </Flex>

        <Card>
          <div className="live-total">
            <div className="live-total-figures">
              <Rate direction="down" value={now.down} />
              <Rate direction="up" value={now.up} />
              <p role="status">
                {live.known
                  ? t('pages.live.moving', { moving, total: rows.length })
                  : t('pages.live.waiting')}
              </p>
            </div>
            <Sparkline
              data={totals.map((s) => s.up)}
              data2={totals.map((s) => s.down)}
              labels={history.map((frame) => new Date(frame.at).toLocaleTimeString())}
              height={isMobile ? 120 : 150}
              strokeWidth={1.75}
              fillOpacity={0.24}
              showTooltip
              showLegend={false}
              valueMax={null}
              stroke={palette.series[1]}
              stroke2={palette.series[0]}
              name1={t('pages.index.upload')}
              name2={t('pages.index.download')}
              yFormatter={SizeFormatter.speedFormat}
            />
          </div>
        </Card>

        <div className="live-grid">
          <Card size="small" title={t('menu.inbounds')} loading={slim.isLoading}>
            {isMobile ? (
              rows.length === 0 ? (
                empty
              ) : (
                <ul className="live-rows">
                  {rows.map((row) => (
                    <li key={row.id}>
                      {name(row)}
                      {idle(row) ? (
                        <span className="live-place">{t('pages.live.idle')}</span>
                      ) : (
                        <>
                          <div className="live-rows-rates">
                            <Rate direction="down" value={row.speed.down} />
                            <Rate direction="up" value={row.speed.up} />
                          </div>
                          <Share value={row.share} />
                        </>
                      )}
                    </li>
                  ))}
                </ul>
              )
            ) : (
              <Table
                rowKey="id"
                size="small"
                columns={columns}
                dataSource={rows}
                pagination={false}
                scroll={{ x: 760 }}
                rowClassName={(row) => (idle(row) ? 'live-idle' : '')}
                locale={{ emptyText: empty }}
              />
            )}
          </Card>

          {readsUsers && (
            <Card size="small" title={t('pages.live.topUsers')}>
              {live.top.length === 0 ? (
                <Empty
                  image={Empty.PRESENTED_IMAGE_SIMPLE}
                  description={live.known ? t('pages.live.noUsers') : t('pages.live.waiting')}
                />
              ) : (
                <ol className="live-users">
                  {live.top.map((user) => (
                    <li key={user.email}>
                      <Link to={`/clients?search=${encodeURIComponent(user.email)}`}>
                        <bdi>{user.email}</bdi>
                      </Link>
                      <div className="live-users-rates">
                        <Rate direction="down" value={user.down} />
                        <Rate direction="up" value={user.up} />
                      </div>
                    </li>
                  ))}
                </ol>
              )}
              {engineOf(protocol) === 'xray' && (
                <p className="live-note">{t('pages.live.xrayUsers')}</p>
              )}
            </Card>
          )}
        </div>
      </Flex>
    </PageShell>
  );
}
