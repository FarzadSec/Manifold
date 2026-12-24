import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Alert, Button, Typography, Upload } from 'antd';
import { UploadOutlined } from '@ant-design/icons';

import { keys } from '@/api/queryKeys';
import type { TunnelEngines } from '@/generated/types';
import { HttpUtil } from '@/utils';
import { isolate } from './benchInfo';

const NAMES: Record<string, string> = {
  xray: 'Xray',
  'sing-box': 'sing-box',
  naive: 'NaiveProxy',
};

async function fetchEngines(): Promise<TunnelEngines> {
  const msg = await HttpUtil.get<TunnelEngines>('/panel/api/tunnels/engines', undefined, {
    silent: true,
  });
  if (!msg.success || !msg.obj) throw new Error(msg.msg || 'Failed to read the engines');
  return msg.obj;
}

// HelperNotice says whether the program a protocol runs beside BackPack is on this server, and takes
// its archive from an admin whose server cannot reach the site it is published on.
export default function HelperNotice({ tool, relayed }: { tool: string; relayed: boolean }) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const [sending, setSending] = useState(false);
  const engines = useQuery({
    queryKey: keys.tunnels.engines(),
    queryFn: fetchEngines,
    refetchInterval: 5000,
  });
  const helper = engines.data?.helpers.find((h) => h.tool === tool);
  const name = NAMES[tool] ?? tool;
  if (!helper) return null;

  async function install(file: File) {
    setSending(true);
    try {
      const form = new FormData();
      form.append('tool', tool);
      form.append('archive', file);
      await HttpUtil.post('/panel/api/tunnels/helpers/install', form);
      void queryClient.invalidateQueries({ queryKey: keys.tunnels.engines() });
    } finally {
      setSending(false);
    }
  }

  return (
    <Alert
      style={{ marginBottom: 16 }}
      type={helper.installed ? 'success' : helper.error ? 'warning' : 'info'}
      showIcon
      title={t(helper.installed ? 'pages.tunnels.helperReady' : 'pages.tunnels.helperNeeded', {
        name,
      })}
      description={
        helper.installed ? (
          relayed && t('pages.tunnels.helperRelay')
        ) : (
          <>
            <div>
              {t('pages.tunnels.helperByHand', {
                file: isolate(helper.archive),
                folder: isolate(engines.data?.folder ?? ''),
              })}
            </div>
            <Typography.Text
              copyable
              dir="ltr"
              style={{ display: 'block', fontSize: 12, wordBreak: 'break-all' }}
            >
              {helper.url}
            </Typography.Text>
            {relayed && <div>{t('pages.tunnels.helperRelay')}</div>}
            <Upload
              showUploadList={false}
              maxCount={1}
              beforeUpload={(file) => {
                void install(file);
                return false;
              }}
            >
              <Button
                size="small"
                loading={sending}
                icon={<UploadOutlined aria-hidden />}
                style={{ marginTop: 8 }}
              >
                {t('pages.tunnels.helperUpload')}
              </Button>
            </Upload>
          </>
        )
      }
    />
  );
}
