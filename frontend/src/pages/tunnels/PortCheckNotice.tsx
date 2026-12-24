import { useTranslation } from 'react-i18next';
import { Alert, Button, Space } from 'antd';

import type { TunnelCheck, TunnelPortConflict } from '@/generated/types';

interface PortCheckNoticeProps {
  check: TunnelCheck | null;
  // onUse takes the free port instead; it says whether the list had the taken one on its own.
  onUse?: (taken: number, free: number) => void;
  canUse?: (taken: number, free: number) => boolean;
}

function ConflictText({ conflict }: { conflict: TunnelPortConflict }) {
  const { t } = useTranslation();
  const port = `${conflict.port}/${conflict.proto}`;
  const what = conflict.name
    ? t(`pages.tunnels.conflict.${conflict.holder}Named`, { port, name: conflict.name })
    : t(`pages.tunnels.conflict.${conflict.holder}`, { port });
  return (
    <>
      {conflict.onRelay
        ? `${t('pages.tunnels.conflict.onRelay', { relay: conflict.onRelay })} `
        : ''}
      {what}
    </>
  );
}

// PortCheckNotice says why a save would be refused, with what holds a taken port and a free one to
// use instead, and what a save that goes through does to the people connected now.
export default function PortCheckNotice({ check, onUse, canUse }: PortCheckNoticeProps) {
  const { t } = useTranslation();
  if (!check) return null;
  const conflict = check.conflict;
  if (check.error) {
    const usable =
      conflict && conflict.free > 0 && onUse && (canUse?.(conflict.port, conflict.free) ?? true);
    return (
      <Alert
        type="error"
        showIcon
        style={{ marginBottom: 12 }}
        title={conflict ? <ConflictText conflict={conflict} /> : check.error}
        action={
          usable ? (
            <Button size="small" onClick={() => onUse(conflict.port, conflict.free)}>
              {t('pages.tunnels.conflict.use', { port: conflict.free })}
            </Button>
          ) : undefined
        }
        description={
          conflict && conflict.free > 0 && !usable ? (
            <Space>{t('pages.tunnels.conflict.free', { port: conflict.free })}</Space>
          ) : undefined
        }
      />
    );
  }
  if (!check.restarts) return null;
  return (
    <Alert
      type="warning"
      showIcon
      style={{ marginBottom: 12 }}
      title={t('pages.tunnels.restartsBackPack')}
    />
  );
}
