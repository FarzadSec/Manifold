import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Statistic } from 'antd';

import { useLiveSpeeds } from '@/api/liveSpeeds';
import Rate from '@/components/live/Rate';

/** What all inbounds pass right now; the live page shows how it is made up. */
export default function LiveTotal() {
  const { t } = useTranslation();
  const live = useLiveSpeeds();
  return (
    <Statistic
      title={<Link to="/live">{t('menu.live')}</Link>}
      value={0}
      formatter={() =>
        live.known ? (
          <span className="live-total-line">
            <Rate direction="down" value={live.total.down} />{' '}
            <Rate direction="up" value={live.total.up} />
          </span>
        ) : (
          '—'
        )
      }
    />
  );
}
