import { useTranslation } from 'react-i18next';
import { Card, Progress } from 'antd';

import { Sparkline } from '@/components/viz';
import type { Status } from '@/models/status';
import type { OverviewHistory } from '@/pages/index/useOverviewHistory';
import { SizeFormatter, TimeFormatter } from '@/utils';

interface RelayVitalsProps {
  status: Status;
  history: OverviewHistory;
}

// The machine the tunnels run on: CPU, memory, its network and how long it has been up.
export default function RelayVitals({ status, history }: RelayVitalsProps) {
  const { t } = useTranslation();
  const loads = status.loads.map((l) => l.toFixed(2)).join(' · ');
  return (
    <Card
      size="small"
      className="relay-card relay-vitals-card"
      title={t('pages.relay.vitals.title')}
    >
      <div className="relay-vitals">
        <div>
          <div className="relay-vital-label">
            <span>{t('pages.index.cpu')}</span>
            <span>{`${status.cpu.percent.toFixed(0)}%`}</span>
          </div>
          <Progress
            percent={status.cpu.percent}
            showInfo={false}
            size="small"
            strokeColor={status.cpu.color}
            aria-label={t('pages.index.cpu')}
          />
          <Sparkline
            data={history.series.cpu}
            height={36}
            stroke={status.cpu.color}
            valueMax={100}
          />
        </div>
        <div>
          <div className="relay-vital-label">
            <span>{t('pages.index.memory')}</span>
            <span>{`${status.mem.percent.toFixed(0)}%`}</span>
          </div>
          <Progress
            percent={status.mem.percent}
            showInfo={false}
            size="small"
            strokeColor={status.mem.color}
            aria-label={t('pages.index.memory')}
          />
          <Sparkline
            data={history.series.mem}
            height={36}
            stroke={status.mem.color}
            valueMax={100}
          />
        </div>
        <div>
          <div className="relay-vital-label">{t('pages.relay.vitals.network')}</div>
          <div className="relay-vital-value">{`↓ ${SizeFormatter.speedFormat(status.netIO.down)}`}</div>
          <div className="relay-vital-value">{`↑ ${SizeFormatter.speedFormat(status.netIO.up)}`}</div>
        </div>
        <div>
          <div className="relay-vital-label">{t('pages.relay.vitals.uptime')}</div>
          <div className="relay-vital-value">{TimeFormatter.formatSecond(status.uptime)}</div>
          <div className="relay-vital-label">
            <span>{t('pages.relay.vitals.load')}</span>
            <span>{loads}</span>
          </div>
          <div className="relay-vital-label">
            <span>{t('pages.relay.vitals.connections')}</span>
            <span>{`TCP ${status.tcpCount} · UDP ${status.udpCount}`}</span>
          </div>
        </div>
      </div>
    </Card>
  );
}
