import { useTranslation } from 'react-i18next';
import { Tag, Tooltip } from 'antd';

import { plainHttpUrl } from '@/lib/net/plainHttp';

// PlainHttpTag marks a node or relay whose token crosses a public network unencrypted.
export default function PlainHttpTag({ url }: { url: string }) {
  const { t } = useTranslation();
  if (!plainHttpUrl(url)) return null;
  return (
    <Tooltip title={t('pages.nodes.plainHttpWarning')}>
      <Tag color="orange" style={{ margin: 0 }}>
        {t('pages.nodes.notEncrypted')}
      </Tag>
    </Tooltip>
  );
}
