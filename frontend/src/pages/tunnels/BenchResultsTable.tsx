import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Button,
  Collapse,
  Descriptions,
  Empty,
  Flex,
  Progress,
  Segmented,
  Space,
  Table,
  Tag,
  Tooltip,
  Typography,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { PlusOutlined, TrophyOutlined } from '@ant-design/icons';

import type { BenchResult } from '@/generated/types';
import { useMediaQuery } from '@/hooks/useMediaQuery';
import {
  type BenchView,
  type RankedResult,
  benchName,
  groupBenchFaults,
  isolate,
  mbps,
  rankBenchResults,
  tuningLabels,
  viewScore,
} from './benchInfo';

const HOLD_COLORS: Record<string, string> = { ok: 'success', slowed: 'warning', cut: 'error' };

interface BenchResultsTableProps {
  results: BenchResult[];
  tuning: BenchResult[];
  // onCreate makes a tunnel of a result; without it the list is only read, as during a test.
  onCreate?: (result: BenchResult) => void;
}

function Ltr({ children }: { children: React.ReactNode }) {
  return (
    <bdi dir="ltr" style={{ whiteSpace: 'nowrap' }}>
      {children}
    </bdi>
  );
}

function DialerTag({ result }: { result: BenchResult }) {
  const { t } = useTranslation();
  if (result.kind !== 'l3' || !result.dialer) return null;
  return (
    <Tag>
      {result.dialer === 'client'
        ? t('pages.tunnels.bench.dialsClient')
        : t('pages.tunnels.bench.dialsServer')}
    </Tag>
  );
}

function TuningTags({ result }: { result: BenchResult }) {
  return tuningLabels(result).map((label) => (
    <Tag key={label} color="gold" dir="ltr">
      {label}
    </Tag>
  ));
}

// Lasting says what the short figures cannot: a long flow, an idle connection, a steady rate.
function Lasting({ result: r }: { result: BenchResult }) {
  const { t } = useTranslation();
  const hold = r.hold?.state;
  return (
    <Space size={4} wrap>
      {hold ? (
        <Tooltip title={t(`pages.tunnels.bench.holdHints.${hold}`)}>
          <Tag color={HOLD_COLORS[hold]}>{t(`pages.tunnels.bench.hold.${hold}`)}</Tag>
        </Tooltip>
      ) : (
        <Tooltip title={t('pages.tunnels.bench.holdHints.none')}>
          <Typography.Text type="secondary">{t('pages.tunnels.bench.hold.none')}</Typography.Text>
        </Tooltip>
      )}
      {r.hold?.idle === 'dead' && <Tag color="error">{t('pages.tunnels.bench.idleDead')}</Tag>}
      {r.failedRounds > 0 && (
        <Tag color="warning">
          {t('pages.tunnels.bench.failedRounds', { n: r.failedRounds, of: r.rounds })}
        </Tag>
      )}
      {r.rounds > 1 && r.spread >= 1 && (
        <Tooltip title={t('pages.tunnels.bench.spreadHint', { n: r.rounds })}>
          <Tag color={r.spread > 40 ? 'warning' : undefined} dir="ltr">
            ±{Math.max(1, Math.round(r.spread / 2))}%
          </Tag>
        </Tooltip>
      )}
    </Space>
  );
}

function ResultDetails({ result: r, tuning }: { result: BenchResult; tuning: BenchResult[] }) {
  const { t } = useTranslation();
  const tried = tuning.filter((x) => x.key === r.key);
  const back = r.hold?.reconnectMs ?? 0;
  const items = [
    r.tcp && r.streams > 0
      ? {
          key: 'load',
          label: t('pages.tunnels.bench.columns.load'),
          children: <Ltr>{`↓ ${mbps(r.loadDownMbps)}  ↑ ${mbps(r.loadUpMbps)} Mbps`}</Ltr>,
        }
      : null,
    r.tcp
      ? {
          key: 'latency',
          label: t('pages.tunnels.bench.columns.latency'),
          children: (
            <Ltr>{`${r.latencyMs.toFixed(1)} ms · ${r.jitterMs.toFixed(1)} · ${r.loss.toFixed(1)}%`}</Ltr>
          ),
        }
      : null,
    r.loadLatencyMs > 0
      ? {
          key: 'loadLatency',
          label: t('pages.tunnels.bench.columns.loadLatency'),
          children: <Ltr>{`${r.loadLatencyMs.toFixed(0)} ms`}</Ltr>,
        }
      : null,
    r.udp
      ? {
          key: 'udpQuality',
          label: t('pages.tunnels.bench.columns.udpQuality'),
          children: (
            <Ltr>{`${r.udpLatencyMs.toFixed(1)} ms · ${Math.max(r.udpLoss, (r.udpDownLoss + r.udpUpLoss) / 2).toFixed(1)}%`}</Ltr>
          ),
        }
      : null,
    r.hold?.state
      ? {
          key: 'hold',
          label: t('pages.tunnels.bench.columns.hold'),
          children: (
            <Ltr>{`${mbps(r.hold.startMbps ?? 0)} → ${mbps(r.hold.endMbps ?? 0)} Mbps · ${r.hold.seconds ?? 0} s`}</Ltr>
          ),
        }
      : null,
    r.hold?.idle
      ? {
          key: 'idle',
          label: t('pages.tunnels.bench.columns.idle'),
          children: t(
            r.hold.idle === 'ok' ? 'pages.tunnels.bench.idleOk' : 'pages.tunnels.bench.idleDead',
            { seconds: isolate(r.hold.idleSeconds ?? 0) },
          ),
        }
      : null,
    back
      ? {
          key: 'back',
          label: t('pages.tunnels.bench.columns.reconnect'),
          children:
            back < 0 ? (
              t('pages.tunnels.bench.neverBack')
            ) : (
              <Ltr>{`${(back / 1000).toFixed(1)} s`}</Ltr>
            ),
        }
      : null,
    r.setupMs > 0
      ? {
          key: 'setup',
          label: t('pages.tunnels.bench.columns.setup'),
          children: <Ltr>{`${(r.setupMs / 1000).toFixed(1)} s`}</Ltr>,
        }
      : null,
  ].filter((i): i is { key: string; label: string; children: React.JSX.Element } => i !== null);
  return (
    <Space orientation="vertical" style={{ width: '100%' }}>
      <Descriptions size="small" column={{ xs: 1, md: 2 }} items={items} />
      {tried.length > 0 && (
        <div>
          <Typography.Text strong>{t('pages.tunnels.bench.tried')}</Typography.Text>
          <ul style={{ margin: 0, paddingInlineStart: 18 }}>
            {tried.map((x, i) => (
              <li key={`${x.why ?? ''}-${i}`}>
                <Ltr>{tuningLabels(x).join(' · ') || t('pages.tunnels.bench.ownDefaults')}</Ltr>
                {': '}
                <Ltr>{x.score.toFixed(1)}</Ltr>
                {x.tuned && ` (${t('pages.tunnels.bench.kept')})`}
              </li>
            ))}
          </ul>
        </div>
      )}
      {(r.warning || r.hold?.error) && (
        <Typography.Text type="secondary" dir="ltr" style={{ display: 'block' }}>
          {[r.warning, r.hold?.error].filter(Boolean).join(' · ')}
        </Typography.Text>
      )}
    </Space>
  );
}

// BenchFaults tells once why tunnels that share a cause did not work, and what would help.
function BenchFaults({ results }: { results: BenchResult[] }) {
  const { t } = useTranslation();
  const groups = useMemo(() => groupBenchFaults(results), [results]);
  if (groups.length === 0) return null;
  const count = groups.reduce((n, g) => n + g.results.length, 0);
  const sideName = (role: string) =>
    role === 'client'
      ? t('pages.tunnels.bench.sideNames.client')
      : t('pages.tunnels.bench.sideNames.server');
  return (
    <Collapse
      size="small"
      items={[
        {
          key: 'faults',
          label: t('pages.tunnels.bench.didNotWork', { count }),
          children: (
            <Space orientation="vertical" size={12} style={{ width: '100%' }}>
              {groups.map((g) => (
                <div key={g.key}>
                  <Typography.Text strong>
                    {t(`pages.tunnels.bench.reasons.${g.reason}`, {
                      where: g.where ? sideName(g.where) : '',
                    })}
                  </Typography.Text>
                  <Flex wrap gap={4} style={{ margin: '4px 0' }}>
                    {g.results.map((r) => (
                      <Tooltip key={r.key} title={r.error || undefined}>
                        <Tag dir="ltr">{benchName(r) + (r.dialer ? ` · ${r.dialer}` : '')}</Tag>
                      </Tooltip>
                    ))}
                  </Flex>
                  <Typography.Text type="secondary">
                    {t(
                      g.reason === 'noAnswer'
                        ? `pages.tunnels.bench.fixes.noAnswer_${g.outer}`
                        : `pages.tunnels.bench.fixes.${g.reason}`,
                      { where: g.where ? sideName(g.where) : '' },
                    )}
                  </Typography.Text>
                </div>
              ))}
            </Space>
          ),
        },
      ]}
    />
  );
}

function CreateButton({ rank, onClick }: { rank: number; onClick: () => void }) {
  const { t } = useTranslation();
  return (
    <Button
      size="small"
      type={rank === 1 ? 'primary' : 'default'}
      icon={<PlusOutlined aria-hidden />}
      onClick={onClick}
    >
      {t('pages.tunnels.bench.createTunnel')}
    </Button>
  );
}

export default function BenchResultsTable({ results, tuning, onCreate }: BenchResultsTableProps) {
  const { t } = useTranslation();
  const { isMobile } = useMediaQuery();
  const [view, setView] = useState<BenchView>('all');
  const rows = useMemo(() => rankBenchResults(results, view), [results, view]);

  const columns: ColumnsType<RankedResult> = [
    {
      title: '#',
      key: 'rank',
      width: 48,
      render: (_, { rank }) =>
        rank === 1 ? <TrophyOutlined aria-label="1" style={{ color: '#faad14' }} /> : rank,
    },
    {
      title: t('pages.tunnels.bench.columns.tunnel'),
      key: 'tunnel',
      render: (_, { result: r, rank }) => (
        <Space orientation="vertical" size={2}>
          <Typography.Text strong={rank === 1}>
            <Ltr>{benchName(r)}</Ltr>
          </Typography.Text>
          <Space size={4} wrap>
            <DialerTag result={r} />
            <TuningTags result={r} />
            {r.udp && !r.tcp && <Tag color="purple">{t('pages.tunnels.bench.udpOnly')}</Tag>}
            {r.tcp && !r.udp && <Tag color="cyan">{t('pages.tunnels.bench.tcpOnly')}</Tag>}
            {r.kind === 'sit' && (
              <Tooltip title={t('pages.tunnels.bench.ipv6OnlyHint')}>
                <Tag color="orange">{t('pages.tunnels.bench.ipv6Only')}</Tag>
              </Tooltip>
            )}
            {r.stage !== 'full' && (
              <Tooltip title={t('pages.tunnels.bench.estimatedHint')}>
                <Tag>{t('pages.tunnels.bench.estimated')}</Tag>
              </Tooltip>
            )}
          </Space>
          {isMobile && onCreate && <CreateButton rank={rank} onClick={() => onCreate(r)} />}
        </Space>
      ),
    },
    {
      title: t('pages.tunnels.bench.columns.score'),
      key: 'score',
      width: isMobile ? 72 : 140,
      render: (_, { result: r }) => (
        <Tooltip title={<Ltr>{`TCP ${r.tcpScore} · UDP ${r.udpScore}`}</Ltr>}>
          {isMobile ? (
            <Typography.Text strong style={{ whiteSpace: 'nowrap' }}>
              {viewScore(r, view).toFixed(1)}
            </Typography.Text>
          ) : (
            <Progress
              percent={viewScore(r, view)}
              size="small"
              format={(p) => (p ?? 0).toFixed(1)}
              status="normal"
            />
          )}
        </Tooltip>
      ),
    },
    {
      title: t('pages.tunnels.bench.columns.tcp'),
      key: 'tcp',
      responsive: ['sm'],
      hidden: view === 'udp',
      render: (_, { result: r }) =>
        r.tcp ? <Ltr>{`↓ ${mbps(r.downMbps)}  ↑ ${mbps(r.upMbps)}`}</Ltr> : '-',
    },
    {
      title: t('pages.tunnels.bench.columns.udp'),
      key: 'udp',
      responsive: ['sm'],
      hidden: view === 'tcp',
      render: (_, { result: r }) =>
        r.udp ? <Ltr>{`↓ ${mbps(r.udpDownMbps)}  ↑ ${mbps(r.udpUpMbps)}`}</Ltr> : '-',
    },
    {
      title: t('pages.tunnels.bench.columns.delay'),
      key: 'delay',
      responsive: ['md'],
      render: (_, { result: r }) => (
        <Ltr>{`${(view === 'udp' || !r.tcp ? r.udpLatencyMs : r.latencyMs).toFixed(0)} ms`}</Ltr>
      ),
    },
    {
      title: t('pages.tunnels.bench.columns.lasting'),
      key: 'lasting',
      responsive: ['md'],
      render: (_, { result }) => <Lasting result={result} />,
    },
    {
      title: t('pages.tunnels.actions'),
      key: 'actions',
      fixed: 'end',
      hidden: !onCreate || isMobile,
      render: (_, { result, rank }) => (
        <CreateButton rank={rank} onClick={() => onCreate?.(result)} />
      ),
    },
  ];

  return (
    <Space orientation="vertical" size={12} style={{ width: '100%' }}>
      <Flex wrap gap={8} align="center">
        <Segmented<BenchView>
          value={view}
          onChange={setView}
          options={[
            { value: 'all', label: t('pages.tunnels.bench.views.all') },
            { value: 'tcp', label: isMobile ? 'TCP' : t('pages.tunnels.bench.views.tcp') },
            { value: 'udp', label: isMobile ? 'UDP' : t('pages.tunnels.bench.views.udp') },
          ]}
        />
        <Typography.Text type="secondary">
          {t(`pages.tunnels.bench.viewHints.${view}`)}
        </Typography.Text>
      </Flex>
      <Table<RankedResult>
        rowKey={({ result }) => result.key}
        size="small"
        columns={columns}
        dataSource={rows}
        pagination={false}
        scroll={isMobile ? undefined : { x: 'max-content' }}
        locale={{ emptyText: <Empty description={t('pages.tunnels.bench.noneYet')} /> }}
        expandable={{
          expandedRowRender: ({ result }) => <ResultDetails result={result} tuning={tuning} />,
        }}
      />
      <BenchFaults results={results} />
    </Space>
  );
}
