import { useId, useMemo } from 'react';
import type { ReactNode } from 'react';
import { theme } from 'antd';

import { useBrandPalette } from '@/hooks/useTheme';
import { USAGE_CRIT_COLOR, USAGE_WARN_COLOR } from '@/models/status';

import { Sparkline } from '@/components/viz';
import { mean, peak } from './useOverviewHistory';

interface VitalTileProps {
  available?: boolean;
  icon: ReactNode;
  label: string;
  percent: number;
  statusColor: string;
  detail: string;
  footLeft: ReactNode;
  footRight: ReactNode;
  data: number[];
  isMobile: boolean;
}

// A label and its figure; the figure keeps its left-to-right order inside a Persian line.
export function labeledFigure(label: string, figure: string): ReactNode {
  return (
    <>
      {label} <bdi dir="ltr">{figure}</bdi>
    </>
  );
}

export default function VitalTile({
  available = true,
  icon,
  label,
  percent,
  statusColor,
  detail,
  footLeft,
  footRight,
  data,
  isMobile,
}: VitalTileProps) {
  const { token } = theme.useToken();
  const palette = useBrandPalette();
  const labelId = useId();
  const strained = statusColor === USAGE_WARN_COLOR || statusColor === USAGE_CRIT_COLOR;
  const stroke = strained ? statusColor : palette.series[0];
  const meanColor = token.colorTextTertiary;

  const referenceLines = useMemo(
    () => (data.length > 1 ? [{ y: mean(data), dash: '3 4', color: meanColor }] : []),
    [data, meanColor],
  );

  return (
    <div
      className={`ov-tile${strained ? ' is-strained' : ''}`}
      role="group"
      aria-labelledby={labelId}
    >
      <div className="ov-tile-head">
        <span className="ov-tile-icon">{icon}</span>
        <span className="ov-kicker" id={labelId}>
          {label}
        </span>
      </div>

      <div className="ov-tile-value">
        <span className="ov-tile-number">{available ? percent.toFixed(1) : '—'}</span>
        {available && <span className="ov-tile-unit">%</span>}
      </div>

      <div className="ov-tile-meter" aria-hidden>
        <span
          style={{ inlineSize: `${available ? Math.min(100, percent) : 0}%`, background: stroke }}
        />
      </div>

      <div className="ov-tile-detail">{available ? <bdi dir="ltr">{detail}</bdi> : '—'}</div>

      <div className="ov-tile-foot">
        <span>{available ? footLeft : '—'}</span>
        <span>{available ? footRight : '—'}</span>
      </div>

      <div className="ov-tile-chart">
        <Sparkline
          data={data}
          height={isMobile ? 48 : 62}
          strokeWidth={1.5}
          fillOpacity={0.3}
          showGrid={false}
          showMarker={false}
          valueMax={peak(data) > 0 ? null : 100}
          stroke={stroke}
          referenceLines={referenceLines}
          yFormatter={(v) => `${v.toFixed(0)}%`}
          name1={label}
        />
      </div>
    </div>
  );
}
