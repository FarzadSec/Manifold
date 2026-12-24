import { useTranslation } from 'react-i18next';
import { Alert, Space, Typography } from 'antd';

import type { TunnelBenchReport } from '@/generated/types';
import { bestSuited, isolate, joinClauses, mbps, pathClauses } from './benchInfo';

// BenchPathCard says in one sentence what the path between the servers does and which kinds
// of tunnel suit it, with the figures of the bare path under it.
export default function BenchPathCard({ report }: { report: TunnelBenchReport }) {
  const { t, i18n } = useTranslation();
  const findings = report.findings ?? [];
  if (findings.length === 0) return null;
  const path = report.path;
  const clauses = pathClauses(findings, path).map(({ code, values }) =>
    t(`pages.tunnels.bench.path.${code}`, values),
  );
  const suited = report.state === 'done' ? bestSuited(report.results) : [];
  const good = findings.length === 1 && findings[0] === 'clean';
  const figures =
    path && (path.tcp || path.udp)
      ? [
          path.latencyMs > 0 ? `${path.latencyMs.toFixed(0)} ms` : '',
          path.downMbps > 0 ? `↓ ${mbps(path.downMbps)}  ↑ ${mbps(path.upMbps)} Mbps` : '',
          path.sumDownMbps > 0 ? `${path.streams}× ↓ ${mbps(path.sumDownMbps)} Mbps` : '',
          path.mtu > 0 ? `MTU ${path.mtu}` : '',
        ].filter(Boolean)
      : [];
  return (
    <Alert
      type={good ? 'success' : 'info'}
      showIcon
      title={t('pages.tunnels.bench.pathSentence', {
        does: joinClauses(clauses, i18n.language),
      })}
      description={
        <Space orientation="vertical" size={2}>
          <span>
            {suited.length > 0
              ? t('pages.tunnels.bench.suitsMeasured', {
                  names: joinClauses(suited.map(isolate), i18n.language),
                })
              : t(`pages.tunnels.bench.suits.${findings[0]}`)}
          </span>
          {figures.length > 0 && (
            <Typography.Text type="secondary">
              {t('pages.tunnels.bench.barePath', { figures: isolate(figures.join(' · ')) })}
            </Typography.Text>
          )}
        </Space>
      }
    />
  );
}
