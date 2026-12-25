import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Divider, Input, Modal, QRCode, message } from 'antd';
import * as OTPAuth from 'otpauth';

import { ClipboardManager } from '@/utils';
import { activateOnKey } from '@/utils/a11y';
import { TotpCodeSchema } from '@/schemas/login';
import './TwoFactorModal.css';

type Type = 'set' | 'confirm';

interface TwoFactorModalProps {
  open: boolean;
  title?: string;
  description?: string;
  token?: string;
  type?: Type;
  // Asks for the account's current password as well.
  askPassword?: boolean;
  // Resolves to false to keep the dialog open.
  onConfirm: (code: string, password: string) => Promise<boolean>;
  onClose: () => void;
}

export default function TwoFactorModal({
  open,
  title = '',
  description = '',
  token = '',
  type = 'set',
  askPassword = false,
  onConfirm,
  onClose,
}: TwoFactorModalProps) {
  const { t } = useTranslation();
  const [messageApi, messageContextHolder] = message.useMessage();
  const [enteredCode, setEnteredCode] = useState('');
  const [password, setPassword] = useState('');
  const [sending, setSending] = useState(false);

  const totp = useMemo(() => {
    if (!open || !token) return null;
    return new OTPAuth.TOTP({
      issuer: 'Manifold',
      label: 'Administrator',
      algorithm: 'SHA1',
      digits: 6,
      period: 30,
      secret: token,
    });
  }, [open, token]);
  const qrValue = totp ? totp.toString() : '';

  const [wasOpen, setWasOpen] = useState(false);
  if (open !== wasOpen) {
    setWasOpen(open);
    if (open) {
      setEnteredCode('');
      setPassword('');
    }
  }

  async function send(code: string) {
    setSending(true);
    try {
      if (await onConfirm(code, password)) onClose();
    } finally {
      setSending(false);
    }
  }

  async function onOk() {
    const codeOk = TotpCodeSchema.safeParse(enteredCode);
    if (!codeOk.success) {
      messageApi.error(
        t(codeOk.error.issues[0]?.message ?? 'pages.settings.security.twoFactorModalError'),
      );
      return;
    }
    if (type === 'set' && totp?.generate() !== codeOk.data) {
      messageApi.error(t('pages.settings.security.twoFactorModalError'));
      return;
    }
    await send(codeOk.data);
  }

  async function copyToken() {
    const ok = await ClipboardManager.copyText(token);
    if (ok) messageApi.success(t('copied'));
  }

  return (
    <>
      {messageContextHolder}
      <Modal
        open={open}
        title={title}
        closable
        onCancel={onClose}
        footer={[
          <Button key="cancel" onClick={onClose}>
            {t('cancel')}
          </Button>,
          <Button
            key="ok"
            type="primary"
            loading={sending}
            disabled={!TotpCodeSchema.safeParse(enteredCode).success || (askPassword && !password)}
            onClick={() => void onOk()}
          >
            {t('confirm')}
          </Button>,
        ]}
      >
        {type === 'set' ? (
          <>
            <p>{t('pages.settings.security.twoFactorModalSteps')}</p>
            <Divider />
            <p>{t('pages.settings.security.twoFactorModalFirstStep')}</p>
            <div
              className="qr-wrap"
              role="button"
              tabIndex={0}
              aria-label={t('copy')}
              onClick={copyToken}
              onKeyDown={activateOnKey(copyToken)}
            >
              <QRCode
                className="qr-code"
                value={qrValue}
                size={180}
                type="svg"
                bordered={false}
                color="#000000"
                bgColor="#ffffff"
                errorLevel="L"
                title={t('copy')}
              />
              <span className="qr-token">{token}</span>
            </div>
            <Divider />
            <p>{t('pages.settings.security.twoFactorModalSecondStep')}</p>
            <Input
              value={enteredCode}
              onChange={(e) => setEnteredCode(e.target.value)}
              style={{ width: '100%' }}
              aria-label={t('twoFactorCode')}
            />
          </>
        ) : (
          <>
            <p>{description}</p>
            <Input
              value={enteredCode}
              onChange={(e) => setEnteredCode(e.target.value)}
              style={{ width: '100%' }}
              aria-label={t('twoFactorCode')}
            />
          </>
        )}
        {askPassword && (
          <div style={{ marginTop: 16 }}>
            <p>{t('pages.access.currentPassword')}</p>
            <Input.Password
              value={password}
              autoComplete="current-password"
              onChange={(e) => setPassword(e.target.value)}
              aria-label={t('pages.access.currentPassword')}
            />
          </div>
        )}
      </Modal>
    </>
  );
}
