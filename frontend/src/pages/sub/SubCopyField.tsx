import { useTranslation } from 'react-i18next';
import { Button } from 'antd';
import { CopyOutlined } from '@ant-design/icons';

import { useSubActions } from './subActions';

interface SubCopyFieldProps {
  label: string;
  value: string;
}

// A value a customer types elsewhere: always left to right, and copied with one large button.
export default function SubCopyField({ label, value }: SubCopyFieldProps) {
  const { t } = useTranslation();
  const { copy } = useSubActions();
  return (
    <div className="sub-field">
      <span className="sub-field-label">{label}</span>
      <code className="sub-field-value" dir="ltr">
        {value}
      </code>
      <Button
        className="sub-field-copy"
        icon={<CopyOutlined aria-hidden />}
        aria-label={`${t('copy')} ${label}`}
        onClick={() => copy(value)}
      >
        {t('copy')}
      </Button>
    </div>
  );
}
