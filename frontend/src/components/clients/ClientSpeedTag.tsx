import { Tag } from 'antd';
import { useTranslation } from 'react-i18next';

import { useLiveSpeeds, useUserSpeed } from '@/api/liveSpeeds';
import type { Speed } from '@/api/liveSpeeds';
import { SizeFormatter } from '@/utils';
import { SPEED_TAG_CLASS_NAME, SPEED_TAG_STYLE } from '@/components/utility/speedTagStyle';

export function ClientSpeedTag({
  speed,
  tableCell = false,
}: {
  speed: Speed;
  tableCell?: boolean;
}) {
  return (
    <Tag
      color="blue"
      className={tableCell ? SPEED_TAG_CLASS_NAME : undefined}
      style={tableCell ? SPEED_TAG_STYLE : undefined}
    >
      <bdi dir="ltr">
        ↑ {SizeFormatter.speedFormat(speed.up)}
        {' / '}↓ {SizeFormatter.speedFormat(speed.down)}
      </bdi>
    </Tag>
  );
}

/** A table cell that says idle for a user who stands still, and a dash while nothing is known. */
export function UserSpeedCell({ email }: { email: string }) {
  const { t } = useTranslation();
  const speed = useUserSpeed(email);
  const { known } = useLiveSpeeds();
  if (speed) return <ClientSpeedTag speed={speed} tableCell />;
  return (
    <Tag color="default" className={SPEED_TAG_CLASS_NAME} style={SPEED_TAG_STYLE}>
      {known ? t('pages.live.idle') : '—'}
    </Tag>
  );
}

export function UserSpeedLine({ email }: { email: string }) {
  const speed = useUserSpeed(email);
  if (!speed) return null;
  return (
    <div className="client-card-speed">
      <ClientSpeedTag speed={speed} />
    </div>
  );
}
