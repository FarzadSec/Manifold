import { useTranslation } from 'react-i18next';
import { Button } from 'antd';
import { DownloadOutlined } from '@ant-design/icons';

import SubQrButton from './SubQrButton';
import SubCopyField from './SubCopyField';
import { subFileUrl, type SubPageFile } from './subPageModel';
import { useSubActions } from './subActions';

interface SubFilesPanelProps {
  kind: 'wireguard' | 'openvpn';
  subUrl: string;
  files: SubPageFile[];
  /** The login OpenVPN Connect asks for. */
  username?: string;
  password?: string;
  usersAtOnce?: number;
}

export default function SubFilesPanel({
  kind,
  subUrl,
  files,
  username,
  password,
  usersAtOnce,
}: SubFilesPanelProps) {
  const { t } = useTranslation();
  const { copy, download } = useSubActions();
  return (
    <>
      {kind === 'openvpn' && username && (
        <div className="sub-card-block">
          <div className="sub-block-title">{t('subscription.yourLogin')}</div>
          <SubCopyField label={t('username')} value={username} />
          {password && <SubCopyField label={t('password')} value={password} />}
          {usersAtOnce !== undefined && (
            <div className="sub-muted">
              {t('subscription.usersAtOnce')}: <bdi>{usersAtOnce > 0 ? usersAtOnce : '∞'}</bdi>
            </div>
          )}
        </div>
      )}
      <ul
        className="sub-file-list"
        aria-label={t('subscription.serverList', { count: files.length })}
      >
        {files.map((file) => (
          <li key={file.n} className="sub-file">
            <span className="sub-file-flag" aria-hidden="true">
              {file.flag || '🌐'}
            </span>
            <span className="sub-file-text">
              <span className="sub-file-title">
                <bdi>{file.title}</bdi>
              </span>
              {(file.city || file.detail) && (
                <span className="sub-file-sub">
                  <bdi>{[file.city, file.detail].filter(Boolean).join(' · ')}</bdi>
                </span>
              )}
            </span>
            <span className="sub-file-actions">
              {kind === 'wireguard' && file.body && (
                <SubQrButton value={file.body} label={file.title} onCopy={copy} />
              )}
              <Button
                type="primary"
                icon={<DownloadOutlined aria-hidden />}
                aria-label={`${t('download')} ${file.name}`}
                onClick={() => download(subFileUrl(subUrl, `${kind}/${file.n}`), file.name)}
              >
                {t('download')}
              </Button>
            </span>
          </li>
        ))}
      </ul>
      {files.length > 1 && (
        <div className="sub-download-all">
          <Button
            size="large"
            block
            icon={<DownloadOutlined aria-hidden />}
            onClick={() => download(subFileUrl(subUrl, `${kind}/all.zip`), `${kind}.zip`)}
          >
            {t('subscription.downloadAllZip')}
          </Button>
        </div>
      )}
    </>
  );
}
