import { ArrowDownOutlined, ArrowUpOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';

import { SizeFormatter } from '@/utils';
import './live.css';

interface RateProps {
  direction: 'up' | 'down';
  value: number;
}

/** One direction of a speed, as the user sees it: down is what they receive. */
export default function Rate({ direction, value }: RateProps) {
  const { t } = useTranslation();
  const Arrow = direction === 'down' ? ArrowDownOutlined : ArrowUpOutlined;
  const name = direction === 'down' ? t('pages.index.download') : t('pages.index.upload');
  return (
    <span className={`live-rate live-rate-${direction}${value > 0 ? '' : ' is-idle'}`} title={name}>
      <Arrow aria-label={name} />
      <bdi dir="ltr">{SizeFormatter.speedFormat(value)}</bdi>
    </span>
  );
}
