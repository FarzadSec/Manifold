import { Tag, Tooltip } from 'antd';

import { SizeFormatter } from '@/utils';
import { SPEED_TAG_CLASS_NAME, SPEED_TAG_STYLE } from '@/components/utility/speedTagStyle';

import type { Speed } from '@/api/liveSpeeds';

interface InboundSpeedTagProps {
  speed: Speed;
  withTooltip?: boolean;
  tableCell?: boolean;
}

// Blue "↑ up / ↓ down" rate tag, optionally with a stacked breakdown tooltip.
export function InboundSpeedTag({
  speed,
  withTooltip = false,
  tableCell = false,
}: InboundSpeedTagProps) {
  const tag = (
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
  if (!withTooltip) return tag;
  return (
    <Tooltip
      title={
        <div dir="ltr">
          <div>↑ {SizeFormatter.speedFormat(speed.up)}</div>
          <div>↓ {SizeFormatter.speedFormat(speed.down)}</div>
        </div>
      }
    >
      {tag}
    </Tooltip>
  );
}
