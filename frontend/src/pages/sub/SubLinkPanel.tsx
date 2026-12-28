import { useTranslation } from 'react-i18next';
import { Button, Collapse, Tag } from 'antd';
import { CopyOutlined, DownloadOutlined } from '@ant-design/icons';

import { LinkTags, parseLinkParts } from '@/lib/xray/link-label';
import { isPostQuantumLink } from '@/lib/xray/inbound-link';
import SubQrButton from './SubQrButton';
import SubAccountLine, { type SubAccount } from './SubAccountLine';
import { fileOwner, subFileUrl } from './subPageModel';
import { useSubActions } from './subActions';

interface SubLinkPanelProps {
  subUrl: string;
  subJsonUrl: string;
  subClashUrl: string;
  /** The account's proxy links, the ones a V2Ray app imports. */
  links: string[];
  username: string;
  account?: SubAccount;
}

const appendRawView = (url: string) => `${url}${url.includes('?') ? '&' : '?'}view=raw`;

export default function SubLinkPanel({
  subUrl,
  subJsonUrl,
  subClashUrl,
  links,
  username,
  account,
}: SubLinkPanelProps) {
  const { t } = useTranslation();
  const { copy, download } = useSubActions();
  const owner = fileOwner(username);
  const formats = [
    { kind: 'JSON', url: subJsonUrl },
    { kind: 'Clash / Mihomo', url: subClashUrl },
  ].filter((f) => f.url);

  return (
    <>
      {subUrl && (
        <div className="sub-card-block sub-link-card">
          <div className="sub-block-title">{t('subscription.yourLink')}</div>
          <code className="sub-link-value" dir="ltr">
            {subUrl}
          </code>
          <div className="sub-actions-row">
            <Button
              type="primary"
              size="large"
              icon={<CopyOutlined aria-hidden />}
              onClick={() => copy(subUrl, t('subscription.linkCopied'))}
            >
              {t('subscription.copyLink')}
            </Button>
            <SubQrButton value={subUrl} label={t('subscription.copyLink')} onCopy={copy} withText />
          </div>
          {username && account && (
            <SubAccountLine username={username} users={account.limitIp ?? 0} onCopy={copy} />
          )}
        </div>
      )}
      {links.length > 0 && (
        <Collapse
          className="sub-servers"
          items={[
            {
              key: 'servers',
              label: t('subscription.serverList', { count: links.length }),
              children: (
                <div className="sub-rows">
                  {links.map((link, idx) => {
                    const parts = parseLinkParts(link);
                    const title = parts?.remark || `${t('subscription.server')} ${idx + 1}`;
                    return (
                      <div key={`${idx}-${link}`} className="sub-row">
                        {parts ? (
                          <LinkTags parts={parts} />
                        ) : (
                          <Tag className="sub-row-tag">LINK</Tag>
                        )}
                        <span className="sub-row-title" dir="auto" title={title}>
                          {title}
                        </span>
                        <div className="sub-row-actions">
                          <Button
                            icon={<CopyOutlined aria-hidden />}
                            onClick={() => copy(link)}
                            aria-label={t('copy')}
                            title={t('copy')}
                          />
                          {!isPostQuantumLink(link) && (
                            <SubQrButton value={link} label={title} onCopy={copy} />
                          )}
                        </div>
                      </div>
                    );
                  })}
                </div>
              ),
            },
          ]}
        />
      )}
      {links.length > 0 && (
        <div className="sub-download-all">
          <Button
            size="large"
            icon={<DownloadOutlined aria-hidden />}
            onClick={() => download(subFileUrl(subUrl, 'v2ray/all.txt'), `${owner}-v2ray.txt`)}
          >
            {t('subscription.downloadAllLinks')}
          </Button>
          <Button
            size="large"
            icon={<CopyOutlined aria-hidden />}
            onClick={() => copy(links.join('\n'), t('subscription.copyAllConfigsCopied'))}
          >
            {t('subscription.copyAllConfigs')}
          </Button>
        </div>
      )}
      {formats.length > 0 && (
        <Collapse
          className="sub-servers"
          size="small"
          items={[
            {
              key: 'formats',
              label: t('subscription.otherFormats'),
              children: (
                <div className="sub-rows">
                  {formats.map((f) => (
                    <div key={f.kind} className="sub-row">
                      <Tag className="sub-row-tag">{f.kind}</Tag>
                      <span className="sub-row-title" dir="ltr" title={f.url}>
                        {f.url}
                      </span>
                      <div className="sub-row-actions">
                        <Button
                          href={appendRawView(f.url)}
                          target="_blank"
                          rel="noopener noreferrer"
                          icon={<DownloadOutlined aria-hidden />}
                          aria-label={t('download')}
                          title={t('download')}
                        />
                        <Button
                          icon={<CopyOutlined aria-hidden />}
                          onClick={() => copy(f.url)}
                          aria-label={t('copy')}
                          title={t('copy')}
                        />
                      </div>
                    </div>
                  ))}
                </div>
              ),
            },
          ]}
        />
      )}
    </>
  );
}
