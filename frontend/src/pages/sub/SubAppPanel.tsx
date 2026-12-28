import { useTranslation } from 'react-i18next';
import { Button, QRCode } from 'antd';
import { CopyOutlined, LoginOutlined } from '@ant-design/icons';

import { useSubActions } from './subActions';

interface SubAppPanelProps {
  kind: 'app' | 'browser';
  subUrl: string;
  appSignIn: string;
}

// DT Connect signs in from its link (a tap) or its QR code (another device); the extension takes the
// subscription link itself.
export default function SubAppPanel({ kind, subUrl, appSignIn }: SubAppPanelProps) {
  const { t } = useTranslation();
  const { copy } = useSubActions();
  return (
    <div className="sub-card-block sub-app-card">
      {kind === 'app' && appSignIn && (
        <>
          <Button
            type="primary"
            size="large"
            block
            icon={<LoginOutlined aria-hidden />}
            href={appSignIn}
            className="sub-big-button"
          >
            {t('subscription.appSignIn')}
          </Button>
          <div className="sub-app-qr">
            <QRCode
              aria-label={t('subscription.appSignIn')}
              value={appSignIn}
              size={176}
              type="svg"
              bordered={false}
              color="#000000"
              bgColor="#ffffff"
            />
            <span className="sub-muted">{t('subscription.appSignInHint')}</span>
          </div>
        </>
      )}
      {kind === 'browser' && <p className="sub-muted">{t('subscription.browserHint')}</p>}
      <Button
        size="large"
        block
        icon={<CopyOutlined aria-hidden />}
        onClick={() => copy(subUrl, t('subscription.linkCopied'))}
      >
        {t('subscription.copyLink')}
      </Button>
    </div>
  );
}
