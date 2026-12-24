import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Alert, Button, Drawer, Input, Modal, Space, Typography, message } from 'antd';
import { CopyOutlined, KeyOutlined } from '@ant-design/icons';

import type { TunnelPairing, TunnelRequest, TunnelView } from '@/generated/types';
import { ClipboardManager, HttpUtil } from '@/utils';
import TunnelBenchCard from '@/pages/tunnels/TunnelBenchCard';

// The address the managing panel reaches this relay at: the page's own origin and base path.
export function relayPanelUrl(): string {
  const base = window.X_UI_BASE_PATH || '/';
  return `${window.location.origin}${base.startsWith('/') ? base : `/${base}`}`;
}

function CopyRow({ label, value }: { label: string; value: string }) {
  const { t } = useTranslation();
  const [messageApi, holder] = message.useMessage();
  return (
    <Space.Compact block>
      {holder}
      <Input aria-label={label} readOnly value={value} style={{ fontFamily: 'monospace' }} />
      <Button
        icon={<CopyOutlined aria-hidden />}
        aria-label={`${t('copy')} ${label}`}
        onClick={async () => {
          if (await ClipboardManager.copyText(value)) messageApi.success(t('copied'));
        }}
      />
    </Space.Compact>
  );
}

export function ImportCodeModal({
  open,
  onClose,
}: {
  open: boolean;
  onClose: (saved: boolean) => void;
}) {
  const { t, i18n } = useTranslation();
  const [code, setCode] = useState('');
  const [busy, setBusy] = useState(false);
  const valid = code.trim().startsWith('manifold-tunnel://');
  return (
    <Modal
      open={open}
      title={t('pages.tunnels.importCode')}
      okText={t('pages.tunnels.importCode')}
      okButtonProps={{ disabled: !valid, loading: busy }}
      onCancel={() => onClose(false)}
      onOk={async () => {
        setBusy(true);
        try {
          const msg = await HttpUtil.post('/panel/api/tunnels/import', { code: code.trim() });
          if (msg.success) {
            setCode('');
            onClose(true);
          }
        } finally {
          setBusy(false);
        }
      }}
      destroyOnHidden
    >
      <Typography.Paragraph dir={i18n.dir()} type="secondary">
        {t('pages.tunnels.importHint')}
      </Typography.Paragraph>
      <Input.TextArea
        aria-label={t('pages.tunnels.pairingCode')}
        autoSize={{ minRows: 4, maxRows: 10 }}
        value={code}
        placeholder="manifold-tunnel://..."
        onChange={(e) => setCode(e.target.value)}
        style={{ fontFamily: 'monospace' }}
      />
    </Modal>
  );
}

function tokenName(now: Date): string {
  const pad = (n: number) => String(n).padStart(2, '0');
  return `relay-${now.getFullYear()}${pad(now.getMonth() + 1)}${pad(now.getDate())}-${pad(now.getHours())}${pad(now.getMinutes())}${pad(now.getSeconds())}`;
}

// A new tunnel-scope token each time: the one shown cannot be read back later, only replaced.
export function RelayTokenModal({ open, onClose }: { open: boolean; onClose: () => void }) {
  const { t, i18n } = useTranslation();
  const [token, setToken] = useState('');
  const [busy, setBusy] = useState(false);
  const url = relayPanelUrl();

  async function create() {
    setBusy(true);
    try {
      const msg = await HttpUtil.post<{ token?: string }>(
        '/panel/api/setting/apiTokens/create',
        { name: tokenName(new Date()), scope: 'tunnel' },
        { headers: { 'Content-Type': 'application/json' } },
      );
      if (msg.success && msg.obj?.token) setToken(msg.obj.token);
    } finally {
      setBusy(false);
    }
  }

  return (
    <Modal
      open={open}
      title={t('pages.relay.token.title')}
      footer={null}
      onCancel={() => {
        setToken('');
        onClose();
      }}
      destroyOnHidden
    >
      <Space orientation="vertical" size={12} style={{ width: '100%' }}>
        <Typography.Paragraph dir={i18n.dir()} type="secondary" style={{ marginBottom: 0 }}>
          {t('pages.relay.token.hint')}
        </Typography.Paragraph>
        <CopyRow label={t('pages.relay.token.url')} value={url} />
        {token ? (
          <>
            <CopyRow label={t('pages.tunnels.relayToken')} value={token} />
            <Alert type="warning" showIcon title={t('pages.relay.token.once')} />
          </>
        ) : (
          <Button
            type="primary"
            icon={<KeyOutlined aria-hidden />}
            loading={busy}
            onClick={() => void create()}
          >
            {t('pages.relay.token.make')}
          </Button>
        )}
      </Space>
    </Modal>
  );
}

async function fetchPairing(id: number, address: string): Promise<TunnelPairing | null> {
  const msg = await HttpUtil.post<TunnelPairing>(`/panel/api/tunnels/pairing/${id}`, { address });
  return msg.success && msg.obj ? msg.obj : null;
}

export function PairingModal({
  tunnel,
  onClose,
}: {
  tunnel: TunnelView | null;
  onClose: () => void;
}) {
  const { t, i18n } = useTranslation();
  const [address, setAddress] = useState('');
  const [pairing, setPairing] = useState<TunnelPairing | null>(null);
  const tunnelId = tunnel?.id;

  const show = (p: TunnelPairing | null) => {
    if (!p) return;
    setPairing(p);
    setAddress(p.address);
  };
  // The parent keys this modal by tunnel, so a fresh one never shows another tunnel's code.
  useEffect(() => {
    if (tunnelId) void fetchPairing(tunnelId, '').then(show);
  }, [tunnelId]);

  return (
    <Modal
      open={!!tunnel}
      title={t('pages.tunnels.pairingCode')}
      footer={null}
      onCancel={onClose}
      destroyOnHidden
    >
      <Typography.Paragraph dir={i18n.dir()} type="secondary">
        {tunnel?.role === 'client'
          ? t('pages.tunnels.pairingHintClient')
          : t('pages.tunnels.pairingHintServer')}
      </Typography.Paragraph>
      <Space.Compact block style={{ marginBottom: 12 }}>
        <Input
          aria-label={t('pages.tunnels.publicAddr')}
          value={address}
          onChange={(e) => setAddress(e.target.value)}
        />
        <Button onClick={() => tunnel && void fetchPairing(tunnel.id, address).then(show)}>
          {t('pages.tunnels.regenerateCode')}
        </Button>
      </Space.Compact>
      {pairing && <CopyRow label={t('pages.tunnels.pairingCode')} value={pairing.code} />}
    </Modal>
  );
}

export function BenchDrawer({
  open,
  isMobile,
  onClose,
  onOpenForm,
}: {
  open: boolean;
  isMobile: boolean;
  onClose: () => void;
  onOpenForm: (draft: TunnelRequest) => void;
}) {
  const { t } = useTranslation();
  return (
    <Drawer
      open={open}
      onClose={onClose}
      title={t('pages.relay.actions.bench')}
      size={isMobile ? '100%' : 960}
      destroyOnHidden
    >
      <TunnelBenchCard onOpenForm={onOpenForm} />
    </Drawer>
  );
}
