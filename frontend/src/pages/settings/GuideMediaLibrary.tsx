import { useRef } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Card, Empty, InputNumber, Popconfirm, Space, Tag, Typography } from 'antd';
import { DeleteOutlined, UploadOutlined } from '@ant-design/icons';

import type { SubGuideMedia } from '@/generated/types';
import { SizeFormatter } from '@/utils';
import { onNumber } from '@/utils/onNumber';

interface GuideMediaLibraryProps {
  media: SubGuideMedia[];
  maxUploadMB: number;
  onMaxUploadChange: (mb: number) => void;
  uploading: boolean;
  onUpload: (file: File) => void;
  onDelete: (name: string) => void;
  mediaUrl: (name: string) => string;
}

const ACCEPT = 'video/mp4,video/webm,image/png,image/jpeg,image/webp';

export default function GuideMediaLibrary({
  media,
  maxUploadMB,
  onMaxUploadChange,
  uploading,
  onUpload,
  onDelete,
  mediaUrl,
}: GuideMediaLibraryProps) {
  const { t } = useTranslation();
  const input = useRef<HTMLInputElement>(null);
  return (
    <Card title={t('pages.settings.guide.media.title')} className="guide-media-card">
      <Typography.Paragraph type="secondary">
        {t('pages.settings.guide.media.desc')}
      </Typography.Paragraph>
      <Space wrap align="center" className="guide-media-toolbar">
        <input
          ref={input}
          type="file"
          accept={ACCEPT}
          hidden
          aria-label={t('pages.settings.guide.media.upload')}
          onChange={(e) => {
            const file = e.target.files?.[0];
            e.target.value = '';
            if (file) onUpload(file);
          }}
        />
        <Button
          type="primary"
          icon={<UploadOutlined aria-hidden />}
          loading={uploading}
          onClick={() => input.current?.click()}
        >
          {t('pages.settings.guide.media.upload')}
        </Button>
        <Space size={6}>
          <Typography.Text>{t('pages.settings.guide.media.maxSize')}</Typography.Text>
          <InputNumber
            min={1}
            max={4096}
            value={maxUploadMB}
            suffix="MB"
            aria-label={t('pages.settings.guide.media.maxSize')}
            onChange={onNumber(onMaxUploadChange)}
          />
        </Space>
      </Space>
      <Typography.Paragraph type="secondary" className="guide-media-hint">
        {t('pages.settings.guide.media.maxSizeDesc')}
      </Typography.Paragraph>
      {media.length === 0 ? (
        <Empty description={t('pages.settings.guide.media.empty')} />
      ) : (
        <div className="guide-media-grid">
          {media.map((m) => (
            <div key={m.name} className="guide-media-item">
              {m.kind === 'video' ? (
                <video src={mediaUrl(m.name)} preload="metadata" controls muted playsInline>
                  <track kind="captions" />
                </video>
              ) : (
                <img src={mediaUrl(m.name)} alt={m.title} loading="lazy" />
              )}
              <div className="guide-media-meta">
                <Typography.Text ellipsis={{ tooltip: m.title }}>{m.title}</Typography.Text>
                <Space size={4}>
                  <Tag>{t(`pages.settings.guide.types.${m.kind}`)}</Tag>
                  <Typography.Text type="secondary">
                    {SizeFormatter.sizeFormat(m.size)}
                  </Typography.Text>
                </Space>
              </div>
              <Popconfirm
                title={t('pages.settings.guide.media.deleteConfirm')}
                onConfirm={() => onDelete(m.name)}
                okButtonProps={{ danger: true }}
              >
                <Button
                  size="small"
                  danger
                  icon={<DeleteOutlined aria-hidden />}
                  aria-label={`${t('pages.settings.guide.remove')} ${m.title}`}
                />
              </Popconfirm>
            </div>
          ))}
        </div>
      )}
    </Card>
  );
}
