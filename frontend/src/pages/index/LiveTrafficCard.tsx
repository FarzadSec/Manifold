import { useMemo } from 'react';
import type { CSSProperties } from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router';
import { Button, Card } from 'antd';
import { RightOutlined } from '@ant-design/icons';

import { useLiveHistory, useLiveRequest, useLiveSpeeds } from '@/api/liveSpeeds';
import { useSlimInbounds } from '@/api/queries/useSlimInbounds';
import Rate from '@/components/live/Rate';
import TrendLine from '@/components/live/TrendLine';
import { useBrandPalette } from '@/hooks/useTheme';
import { protocolName } from '@/lib/protocolNames';
import { liveRows, toLiveInbounds, totalsOf } from '@/pages/live/liveRows';

const SHOWN = 5;
const HISTORY_SLOTS = 60;

// The fastest inbounds of the moment; the live page lists every one.
export default function LiveTrafficCard() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const palette = useBrandPalette();
  const { data } = useSlimInbounds();
  useLiveRequest({ inbounds: true });
  const live = useLiveSpeeds();
  const history = useLiveHistory();
  const inbounds = useMemo(() => toLiveInbounds(data ?? []), [data]);
  const rows = useMemo(
    () =>
      liveRows(inbounds, history)
        .filter((row) => row.recent > 0)
        .slice(0, SHOWN),
    [inbounds, history],
  );
  const now = totalsOf(inbounds, history.slice(-1))[0] ?? { up: 0, down: 0 };
  const colors = { '--live-down': palette.series[0], '--live-up': palette.series[1] };

  return (
    <Card
      size="small"
      className="ov-live"
      style={colors as CSSProperties}
      title={
        <span className="ov-live-title">
          {t('menu.live')}
          <span className="ov-live-total">
            <Rate direction="down" value={now.down} />
            <Rate direction="up" value={now.up} />
          </span>
        </span>
      }
      extra={
        <Button type="link" size="small" onClick={() => void navigate('/live')}>
          {t('pages.live.all')} <RightOutlined aria-hidden />
        </Button>
      }
    >
      {rows.length === 0 ? (
        <span className="ov-sub">
          {live.known ? t('pages.live.nothingMoves') : t('pages.live.waiting')}
        </span>
      ) : (
        <ul className="ov-live-rows">
          {rows.map((row) => (
            <li key={row.id}>
              <span className="ov-live-name">
                <strong>
                  <bdi>{row.name}</bdi>
                </strong>{' '}
                <span className="ov-sub">{protocolName(row.protocol)}</span>
              </span>
              <TrendLine values={row.trend} slots={HISTORY_SLOTS} label={t('pages.live.trend')} />
              <Rate direction="down" value={row.speed.down} />
              <Rate direction="up" value={row.speed.up} />
            </li>
          ))}
        </ul>
      )}
    </Card>
  );
}
