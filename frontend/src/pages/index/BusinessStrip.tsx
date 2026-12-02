import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router';
import { useQuery } from '@tanstack/react-query';
import { Alert, Button, Card } from 'antd';
import {
  ClockCircleOutlined,
  ClusterOutlined,
  CloudDownloadOutlined,
  RightOutlined,
  StopOutlined,
  TeamOutlined,
} from '@ant-design/icons';

import { keys } from '@/api/queryKeys';
import { useAccess } from '@/api/queries/useAccess';
import type { PanelSummary } from '@/generated/types';
import { HttpUtil, SizeFormatter } from '@/utils';
import { isTunnelEdition } from '@/utils/edition';
import ProtocolMixPanel from './ProtocolMixPanel';

interface LedgerRowProps {
  icon: ReactNode;
  label: string;
  value: ReactNode;
  detail?: ReactNode;
  tone?: 'warn' | 'bad';
  onOpen?: () => void;
}

function LedgerRow({ icon, label, value, detail, tone, onOpen }: LedgerRowProps) {
  const body = (
    <>
      <span className="ov-ledger-icon">{icon}</span>
      <span className="ov-ledger-text">
        <span className="ov-ledger-label">{label}</span>
        {detail && <span className="ov-ledger-detail">{detail}</span>}
      </span>
      <span className="ov-ledger-value">
        <bdi dir="ltr">{value}</bdi>
      </span>
      {onOpen && <RightOutlined aria-hidden className="ov-ledger-chevron" />}
    </>
  );
  return (
    <div role="group" aria-label={label} className={`ov-ledger-row${tone ? ` is-${tone}` : ''}`}>
      {onOpen ? (
        <button type="button" className="ov-ledger-hit" onClick={onOpen}>
          {body}
        </button>
      ) : (
        <div className="ov-ledger-hit">{body}</div>
      )}
    </div>
  );
}

// Decorative strands behind the hero number, the brand mark drawn large.
function HeroStrands() {
  return (
    <svg className="ov-hero-strands" viewBox="0 0 420 220" aria-hidden="true" focusable="false">
      <path d="M0 30C150 30 190 110 300 110M0 190C150 190 190 110 300 110M0 110H300" />
      <path d="M0 70C140 70 200 110 300 110M0 150C140 150 200 110 300 110" />
      <path className="ov-hero-strands-trunk" d="M300 110H420" />
    </svg>
  );
}

export function BusinessTiles({ summary, mix }: { summary: PanelSummary; mix?: ReactNode }) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const u = summary.users;
  const toUsers = () => void navigate('/clients');
  const nodesDown = summary.nodesTotal - summary.nodesOnline;
  const onlineShare = u.active > 0 ? Math.round((u.online / u.active) * 100) : 0;
  return (
    <>
      <div className="ov-biz">
        <section className="ov-hero" role="group" aria-label={t('pages.index.biz.online')}>
          <HeroStrands />
          <div className="ov-hero-main">
            <div className="ov-hero-kicker">
              <span className="online-dot" aria-hidden />
              {t('pages.index.biz.online')}
            </div>
            <div className="ov-hero-figure">
              <span className="ov-hero-number">{u.online.toLocaleString()}</span>
              <span className="ov-hero-of">
                {t('pages.index.biz.ofActive', { total: u.active.toLocaleString() })}
              </span>
            </div>
            <div className="ov-hero-meter" aria-hidden>
              <span style={{ inlineSize: `${Math.min(100, onlineShare)}%` }} />
            </div>
          </div>
          {mix}
        </section>

        <Card className="ov-ledger" styles={{ body: { padding: 6 } }}>
          <LedgerRow
            icon={<TeamOutlined aria-hidden />}
            label={t('pages.index.biz.active')}
            value={u.active.toLocaleString()}
            detail={t('pages.index.biz.ofTotal', { total: u.total })}
            onOpen={toUsers}
          />
          <LedgerRow
            icon={<ClockCircleOutlined aria-hidden />}
            label={t('pages.index.biz.expiring')}
            value={u.expiring.toLocaleString()}
            detail={t('pages.index.biz.expired', { count: u.expired })}
            tone={u.expiring > 0 ? 'warn' : undefined}
            onOpen={toUsers}
          />
          <LedgerRow
            icon={<StopOutlined aria-hidden />}
            label={t('pages.index.biz.limited')}
            value={u.limited.toLocaleString()}
            detail={t('pages.index.biz.disabled', { count: u.disabled })}
            onOpen={toUsers}
          />
          <LedgerRow
            icon={<CloudDownloadOutlined aria-hidden />}
            label={t('pages.index.biz.today')}
            value={SizeFormatter.sizeFormat(summary.trafficToday)}
          />
          {summary.nodesTotal > 0 && (
            <LedgerRow
              icon={<ClusterOutlined aria-hidden />}
              label={t('pages.index.biz.nodes')}
              value={`${summary.nodesOnline} / ${summary.nodesTotal}`}
              detail={
                nodesDown > 0 ? t('pages.index.biz.nodesDown', { count: nodesDown }) : undefined
              }
              tone={nodesDown > 0 ? 'bad' : undefined}
              onOpen={() => void navigate('/nodes')}
            />
          )}
        </Card>
      </div>
      {summary.backupsFailing > 0 && (
        <Alert
          type="error"
          showIcon
          className="ov-biz-alert"
          title={t('pages.index.biz.backupsFailing', { count: summary.backupsFailing })}
          action={
            <Button type="link" size="small" onClick={() => void navigate('/backups')}>
              {t('pages.index.biz.open')}
            </Button>
          }
        />
      )}
      {summary.webhooksFailed > 0 && (
        <Alert
          type="warning"
          showIcon
          className="ov-biz-alert"
          title={t('pages.index.biz.webhooksFailed', { count: summary.webhooksFailed })}
          action={
            <Button type="link" size="small" onClick={() => void navigate('/webhooks')}>
              {t('pages.index.biz.open')}
            </Button>
          }
        />
      )}
    </>
  );
}

// A relay has no users, sales or nodes to count.
export default function BusinessStrip() {
  const relay = isTunnelEdition();
  const access = useAccess();
  const summary = useQuery({
    enabled: !relay,
    queryKey: keys.server.summary(),
    queryFn: async () => {
      const msg = await HttpUtil.get<PanelSummary>('/panel/api/server/summary', undefined, {
        silent: true,
      });
      if (!msg?.success || !msg.obj) throw new Error(msg?.msg || 'Request failed');
      return msg.obj;
    },
    refetchInterval: 15_000,
  });
  if (!summary.data || relay) return null;
  return (
    <BusinessTiles
      summary={summary.data}
      mix={access.can('pool:read') ? <ProtocolMixPanel /> : undefined}
    />
  );
}
