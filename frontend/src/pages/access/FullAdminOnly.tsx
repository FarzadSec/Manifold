import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Alert, ConfigProvider } from 'antd';

import { useAccess } from '@/api/queries/useAccess';

// Greys out what decides who runs the panel for an account that may not change it.
export default function FullAdminOnly({ children }: { children: ReactNode }) {
  const { fullAdmin } = useAccess();
  if (fullAdmin) return <>{children}</>;
  return <ConfigProvider componentDisabled>{children}</ConfigProvider>;
}

export function FullAdminNote() {
  const { t } = useTranslation();
  const { fullAdmin } = useAccess();
  if (fullAdmin) return null;
  return (
    <Alert
      type="info"
      showIcon
      style={{ marginBottom: 12 }}
      title={t('pages.access.fullAdminOnly')}
    />
  );
}
