import { useTranslation } from 'react-i18next';
import { Alert, Col } from 'antd';

import { useNativeEnginesQuery } from '@/api/queries/useNativeEnginesQuery';
import { useDatepicker } from '@/hooks/useDatepicker';
import { IntlUtil } from '@/utils';

interface NamedInbound {
  id: number;
  remark: string;
  tag: string;
}

// An inbound can be switched on and still not run: its port taken, its program missing.
// Renders a column of the page's row, or nothing, so that no gap is left without failures.
export default function EngineFailuresAlert({ inbounds }: { inbounds: NamedInbound[] }) {
  const { t } = useTranslation();
  const { datepicker } = useDatepicker();
  const { data: engines } = useNativeEnginesQuery(true, 15_000);
  const failures = (engines ?? []).flatMap((engine) => engine.failures ?? []);
  const nameOf = (id: number) => {
    const inbound = inbounds.find((candidate) => candidate.id === id);
    return inbound?.remark || inbound?.tag || `#${id}`;
  };
  if (failures.length === 0) return null;
  return (
    <Col span={24}>
      <Alert
        type="error"
        showIcon
        title={t('pages.inbounds.engineDown')}
        description={failures.map((failure) => (
          <div key={failure.inboundId}>
            <strong>{nameOf(failure.inboundId)}</strong>
            {' — '}
            <bdi dir="ltr">{failure.reason}</bdi>{' '}
            {t('pages.inbounds.engineDownRetry', {
              time: IntlUtil.formatDate(failure.nextTry, datepicker),
            })}
          </div>
        ))}
      />
    </Col>
  );
}
