import { useTranslation } from 'react-i18next';
import { Button } from 'antd';
import { DownloadOutlined } from '@ant-design/icons';

import { l2tpAccountsFromLinks } from '@/lib/xray/l2tp-link';
import SubCopyField from './SubCopyField';
import { fileOwner, subFileUrl } from './subPageModel';
import { useSubActions } from './subActions';

interface SubL2tpPanelProps {
  subUrl: string;
  username: string;
  links: string[];
  usersAtOnce?: number;
}

// No app imports L2TP: each value is typed into the device's own VPN settings, so each is copied alone.
export default function SubL2tpPanel({ subUrl, username, links, usersAtOnce }: SubL2tpPanelProps) {
  const { t } = useTranslation();
  const { download } = useSubActions();
  const accounts = l2tpAccountsFromLinks(links);
  return (
    <>
      {accounts.map(({ key, account }) => (
        <div key={key} className="sub-card-block">
          {account.remark && (
            <div className="sub-block-title">
              <bdi>{account.remark}</bdi>
            </div>
          )}
          <SubCopyField label={t('subscription.l2tpType')} value="L2TP/IPsec PSK" />
          <SubCopyField label={t('subscription.server')} value={account.host} />
          <SubCopyField label={t('username')} value={account.username} />
          <SubCopyField label={t('password')} value={account.password} />
          {account.psk && <SubCopyField label={t('subscription.psk')} value={account.psk} />}
        </div>
      ))}
      {usersAtOnce !== undefined && (
        <div className="sub-muted">
          {t('subscription.usersAtOnce')}: <bdi>{usersAtOnce > 0 ? usersAtOnce : '∞'}</bdi>
        </div>
      )}
      {accounts.length > 0 && (
        <div className="sub-download-all">
          <Button
            size="large"
            block
            icon={<DownloadOutlined aria-hidden />}
            onClick={() =>
              download(subFileUrl(subUrl, 'l2tp/all.txt'), `${fileOwner(username)}-l2tp.txt`)
            }
          >
            {t('subscription.downloadAll')}
          </Button>
        </div>
      )}
    </>
  );
}
