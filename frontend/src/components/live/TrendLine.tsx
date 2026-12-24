import { useMemo } from 'react';

import './live.css';

interface TrendLineProps {
  /** Newest last. */
  values: readonly number[];
  /** The number of places the line has, so a short history does not stretch over the whole width. */
  slots: number;
  label: string;
}

const WIDTH = 120;
const HEIGHT = 28;

// A line of plain SVG: the live view draws one per inbound every two seconds.
export default function TrendLine({ values, slots, label }: TrendLineProps) {
  const { line, area } = useMemo(() => {
    const top = Math.max(...values, 1);
    const step = WIDTH / Math.max(slots - 1, 1);
    const start = WIDTH - (values.length - 1) * step;
    const points = values.map((value, i) => {
      const x = start + i * step;
      const y = HEIGHT - 2 - (value / top) * (HEIGHT - 5);
      return `${x.toFixed(1)},${y.toFixed(1)}`;
    });
    return {
      line: points.join(' '),
      area:
        points.length > 1
          ? `${start.toFixed(1)},${HEIGHT} ${points.join(' ')} ${WIDTH},${HEIGHT}`
          : '',
    };
  }, [values, slots]);
  return (
    <svg
      className="live-trend"
      viewBox={`0 0 ${WIDTH} ${HEIGHT}`}
      preserveAspectRatio="none"
      role="img"
      aria-label={label}
    >
      <line className="live-trend-base" x1="0" x2={WIDTH} y1={HEIGHT - 1} y2={HEIGHT - 1} />
      {area && <polygon className="live-trend-area" points={area} />}
      {values.length > 1 && <polyline className="live-trend-line" points={line} />}
    </svg>
  );
}
