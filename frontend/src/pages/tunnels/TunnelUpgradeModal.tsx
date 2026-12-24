import { useQuery } from '@tanstack/react-query';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Alert, Button, Empty, Input, Modal, Popconfirm, Space, Spin, Tag, Typography } from 'antd';
import { ArrowRightOutlined } from '@ant-design/icons';

import { keys } from '@/api/queryKeys';
import type { TunnelRelay, TunnelUpgrade, TunnelUpgradeResult } from '@/generated/types';
import { ClipboardManager, HttpUtil } from '@/utils';
import { getMessage } from '@/utils/messageBus';
import { isTunnelEdition } from '@/utils/edition';
import { labelOfId } from './protocols';

async function fetchUpgrades(): Promise<TunnelUpgrade[]> {
  const msg = await HttpUtil.get<TunnelUpgrade[]>('/panel/api/tunnels/upgrades', undefined, {
    silent: true,
  });
  if (!msg.success) throw new Error(msg.msg || 'Failed to read the tunnels to move');
  return Array.isArray(msg.obj) ? msg.obj : [];
}

interface TunnelUpgradeModalProps {
  open: boolean;
  relays: TunnelRelay[];
  // onMoved reads the tunnels again; the results stay on screen, with codes that have to be carried.
  onMoved: () => void;
  onClose: () => void;
}

// TunnelUpgradeModal moves tunnels from BackPack 1.8 to 2.1, saying first what each one becomes.
export default function TunnelUpgradeModal({
  open,
  relays,
  onMoved,
  onClose,
}: TunnelUpgradeModalProps) {
  const { t, i18n } = useTranslation();
  const [busy, setBusy] = useState<number | 'all' | null>(null);
  const [results, setResults] = useState<TunnelUpgradeResult[]>([]);
  const upgrades = useQuery({
    queryKey: keys.tunnels.upgrades(),
    queryFn: fetchUpgrades,
    enabled: open,
    gcTime: 0,
  });
  const rows = upgrades.data ?? [];
  const movable = rows.filter((r) => !r.error);
  const relayName = (id: number) => relays.find((r) => r.id === id)?.name ?? `#${id}`;

  async function move(ids: number[], what: number | 'all') {
    setBusy(what);
    try {
      const msg = await HttpUtil.post<TunnelUpgradeResult[]>(
        '/panel/api/tunnels/upgrade',
        { ids },
        { headers: { 'Content-Type': 'application/json' }, silentSuccess: true },
      );
      if (msg.success && msg.obj) {
        const done = msg.obj;
        setResults((old) => [...old.filter((o) => !done.some((d) => d.id === o.id)), ...done]);
      }
      await upgrades.refetch();
      onMoved();
    } finally {
      setBusy(null);
    }
  }

  function close() {
    setResults([]);
    onClose();
  }

  return (
    <Modal
      open={open}
      width={720}
      title={t('pages.tunnels.upgrade.title')}
      onCancel={close}
      footer={
        <Space wrap>
          <Button onClick={close}>{t('close')}</Button>
          {movable.length > 1 && (
            <Popconfirm
              title={t('pages.tunnels.upgrade.confirm')}
              onConfirm={() =>
                void move(
                  movable.map((r) => r.id),
                  'all',
                )
              }
            >
              <Button type="primary" loading={busy === 'all'} disabled={busy !== null}>
                {t('pages.tunnels.upgrade.moveAll', { count: movable.length })}
              </Button>
            </Popconfirm>
          )}
        </Space>
      }
    >
      <Typography.Paragraph type="secondary">
        {t('pages.tunnels.upgrade.intro')}
      </Typography.Paragraph>
      {isTunnelEdition() && (
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 12 }}
          title={t('pages.tunnels.upgrade.onRelay')}
        />
      )}
      {results.map((r) => (
        <Alert
          key={r.id}
          type={r.error ? 'error' : r.code ? 'warning' : 'success'}
          showIcon
          style={{ marginBottom: 12 }}
          title={
            r.error
              ? `${r.name}: ${r.error}`
              : t(r.code ? 'pages.tunnels.upgrade.carry' : 'pages.tunnels.upgrade.done', {
                  name: r.name,
                })
          }
          description={
            r.code ? (
              <Space.Compact block>
                <Input
                  readOnly
                  dir="ltr"
                  value={r.code}
                  aria-label={t('pages.tunnels.pairingCode')}
                  style={{ fontFamily: 'monospace' }}
                />
                <Button
                  onClick={async () => {
                    if (await ClipboardManager.copyText(r.code ?? ''))
                      getMessage().success(t('copied'));
                  }}
                >
                  {t('copy')}
                </Button>
              </Space.Compact>
            ) : undefined
          }
        />
      ))}
      <Spin spinning={upgrades.isLoading} delay={200} aria-live="off">
        {upgrades.isError && <Alert type="error" showIcon title={String(upgrades.error)} />}
        {!upgrades.isLoading && !upgrades.isError && rows.length === 0 && results.length === 0 && (
          <Empty
            image={Empty.PRESENTED_IMAGE_SIMPLE}
            description={t('pages.tunnels.upgrade.none')}
          />
        )}
        {rows.map((r) => (
          <div
            key={r.id}
            style={{
              display: 'flex',
              gap: 12,
              alignItems: 'flex-start',
              justifyContent: 'space-between',
              padding: '10px 0',
              borderTop: '1px solid var(--ant-color-border-secondary, rgba(128,128,128,0.2))',
            }}
          >
            <Space orientation="vertical" size={2}>
              <Space size={6} wrap>
                <Typography.Text strong>{r.name}</Typography.Text>
                {r.to && (
                  <Space size={6}>
                    <Tag style={{ marginInlineEnd: 0 }}>{labelOfId(r.from, true)}</Tag>
                    <ArrowRightOutlined aria-hidden rotate={i18n.dir() === 'rtl' ? 180 : 0} />
                    <Tag color="blue" style={{ marginInlineEnd: 0 }}>
                      {labelOfId(r.to)}
                    </Tag>
                  </Space>
                )}
              </Space>
              {r.error ? (
                <Typography.Text type="danger">{r.error}</Typography.Text>
              ) : (
                <>
                  {r.changes.map((c) => (
                    <Typography.Text key={c} type="warning">
                      {t(`pages.tunnels.upgrade.changes.${c}`, {
                        from: labelOfId(r.from, true),
                        to: labelOfId(r.to),
                      })}
                    </Typography.Text>
                  ))}
                  <Typography.Text type="secondary">
                    {r.relayId > 0
                      ? t('pages.tunnels.upgrade.viaRelay', { relay: relayName(r.relayId) })
                      : t('pages.tunnels.upgrade.byCode')}
                  </Typography.Text>
                </>
              )}
            </Space>
            {!r.error && (
              <Button
                loading={busy === r.id}
                disabled={busy !== null}
                aria-label={`${t('pages.tunnels.upgrade.move')} ${r.name}`}
                onClick={() => void move([r.id], r.id)}
              >
                {t('pages.tunnels.upgrade.move')}
              </Button>
            )}
          </div>
        ))}
      </Spin>
    </Modal>
  );
}
