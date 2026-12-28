import { useTranslation } from 'react-i18next';
import { Button, Card, Input, Segmented, Select, Space, Tooltip, Typography } from 'antd';
import {
  ArrowDownOutlined,
  ArrowUpOutlined,
  DeleteOutlined,
  PlusOutlined,
} from '@ant-design/icons';

import type { GuideBlock, SubGuideMedia } from '@/generated/types';
import { GUIDE_TONES, moveItem, type GuideBlockIssue } from '@/lib/subGuide/blocks';

interface GuideBlockEditorProps {
  block: GuideBlock;
  index: number;
  count: number;
  dir: 'rtl' | 'ltr';
  media: SubGuideMedia[];
  issue?: GuideBlockIssue;
  onChange: (block: GuideBlock) => void;
  onMove: (to: number) => void;
  onRemove: () => void;
}

function FieldLabel({ children }: { children: string }) {
  return (
    <Typography.Text type="secondary" className="guide-field-label">
      {children}
    </Typography.Text>
  );
}

export default function GuideBlockEditor({
  block,
  index,
  count,
  dir,
  media,
  issue,
  onChange,
  onMove,
  onRemove,
}: GuideBlockEditorProps) {
  const { t } = useTranslation();
  const status = (field: GuideBlockIssue['field']) =>
    issue?.field === field ? 'error' : undefined;
  const set = (patch: Partial<GuideBlock>) => onChange({ ...block, ...patch });
  const typeLabel = t(`pages.settings.guide.types.${block.type}`);

  const textArea = (field: 'text', placeholder?: string) => (
    <Input.TextArea
      dir={dir}
      value={block[field] ?? ''}
      status={status(field)}
      autoSize={{ minRows: 2, maxRows: 10 }}
      placeholder={placeholder}
      aria-label={`${typeLabel} ${index + 1}`}
      onChange={(e) => set({ [field]: e.target.value })}
    />
  );

  const mediaSource = block.url !== undefined && block.media === undefined ? 'link' : 'upload';
  const kindMedia = media.filter((m) => m.kind === block.type);

  return (
    <Card
      size="small"
      className="guide-block-card"
      title={
        <Space size={8}>
          <span className="guide-block-index">{index + 1}</span>
          {typeLabel}
        </Space>
      }
      extra={
        <Space size={4}>
          <Tooltip title={t('pages.settings.guide.moveUp')}>
            <Button
              size="small"
              icon={<ArrowUpOutlined aria-hidden />}
              aria-label={`${t('pages.settings.guide.moveUp')} ${index + 1}`}
              disabled={index === 0}
              onClick={() => onMove(index - 1)}
            />
          </Tooltip>
          <Tooltip title={t('pages.settings.guide.moveDown')}>
            <Button
              size="small"
              icon={<ArrowDownOutlined aria-hidden />}
              aria-label={`${t('pages.settings.guide.moveDown')} ${index + 1}`}
              disabled={index === count - 1}
              onClick={() => onMove(index + 1)}
            />
          </Tooltip>
          <Tooltip title={t('pages.settings.guide.remove')}>
            <Button
              size="small"
              danger
              icon={<DeleteOutlined aria-hidden />}
              aria-label={`${t('pages.settings.guide.remove')} ${index + 1}`}
              onClick={onRemove}
            />
          </Tooltip>
        </Space>
      }
    >
      <div className="guide-block-fields">
        {block.type === 'heading' && (
          <Input
            dir={dir}
            value={block.text ?? ''}
            status={status('text')}
            aria-label={`${typeLabel} ${index + 1}`}
            onChange={(e) => set({ text: e.target.value })}
          />
        )}
        {block.type === 'paragraph' && (
          <>
            {textArea('text')}
            <Typography.Text type="secondary">
              {t('pages.settings.guide.fields.textHint')}
            </Typography.Text>
          </>
        )}
        {block.type === 'callout' && (
          <>
            <Segmented
              value={block.tone ?? 'info'}
              onChange={(tone) => set({ tone: String(tone) })}
              options={GUIDE_TONES.map((tone) => ({
                value: tone,
                label: t(`pages.settings.guide.tones.${tone}`),
              }))}
            />
            {textArea('text')}
          </>
        )}
        {block.type === 'steps' && (
          <>
            {(block.items ?? []).map((item, i, items) => (
              <div key={i} className="guide-step-row">
                <span className="guide-step-number">{i + 1}</span>
                <Input.TextArea
                  dir={dir}
                  value={item}
                  status={status('items') && item.trim() === '' ? 'error' : undefined}
                  autoSize={{ minRows: 1, maxRows: 6 }}
                  aria-label={`${t('pages.settings.guide.fields.step')} ${i + 1}`}
                  onChange={(e) =>
                    set({ items: items.map((v, j) => (j === i ? e.target.value : v)) })
                  }
                />
                <Button
                  size="small"
                  icon={<ArrowUpOutlined aria-hidden />}
                  aria-label={`${t('pages.settings.guide.moveUp')} ${t('pages.settings.guide.fields.step')} ${i + 1}`}
                  disabled={i === 0}
                  onClick={() => set({ items: moveItem(items, i, i - 1) })}
                />
                <Button
                  size="small"
                  danger
                  icon={<DeleteOutlined aria-hidden />}
                  aria-label={`${t('pages.settings.guide.remove')} ${t('pages.settings.guide.fields.step')} ${i + 1}`}
                  disabled={items.length === 1}
                  onClick={() => set({ items: items.filter((_, j) => j !== i) })}
                />
              </div>
            ))}
            <Button
              size="small"
              icon={<PlusOutlined aria-hidden />}
              onClick={() => set({ items: [...(block.items ?? []), ''] })}
            >
              {t('pages.settings.guide.fields.addStep')}
            </Button>
          </>
        )}
        {block.type === 'button' && (
          <>
            <FieldLabel>{t('pages.settings.guide.fields.label')}</FieldLabel>
            <Input
              dir={dir}
              value={block.label ?? ''}
              status={status('label')}
              aria-label={t('pages.settings.guide.fields.label')}
              onChange={(e) => set({ label: e.target.value })}
            />
            <FieldLabel>{t('pages.settings.guide.fields.url')}</FieldLabel>
            <Input
              dir="ltr"
              value={block.url ?? ''}
              status={status('url')}
              placeholder="https://"
              aria-label={t('pages.settings.guide.fields.url')}
              onChange={(e) => set({ url: e.target.value.trim() })}
            />
          </>
        )}
        {(block.type === 'video' || block.type === 'image') && (
          <>
            <Segmented
              value={mediaSource}
              onChange={(source) =>
                onChange(
                  source === 'link'
                    ? { type: block.type, text: block.text, url: '' }
                    : { type: block.type, text: block.text },
                )
              }
              options={[
                { value: 'upload', label: t('pages.settings.guide.fields.sourceUpload') },
                { value: 'link', label: t('pages.settings.guide.fields.sourceLink') },
              ]}
            />
            {mediaSource === 'upload' ? (
              <Select
                value={block.media}
                status={status('media')}
                placeholder={t('pages.settings.guide.fields.pickMedia')}
                aria-label={t('pages.settings.guide.fields.pickMedia')}
                notFoundContent={t('pages.settings.guide.media.empty')}
                options={kindMedia.map((m) => ({ value: m.name, label: m.title }))}
                onChange={(name: string) =>
                  onChange({ type: block.type, text: block.text, media: name })
                }
              />
            ) : (
              <Input
                dir="ltr"
                value={block.url ?? ''}
                status={status('url') ?? status('media')}
                placeholder="https://"
                aria-label={t('pages.settings.guide.fields.url')}
                onChange={(e) =>
                  onChange({ type: block.type, text: block.text, url: e.target.value.trim() })
                }
              />
            )}
            <FieldLabel>{t('pages.settings.guide.fields.caption')}</FieldLabel>
            <Input
              dir={dir}
              value={block.text ?? ''}
              status={status('text')}
              aria-label={t('pages.settings.guide.fields.caption')}
              onChange={(e) => set({ text: e.target.value || undefined })}
            />
          </>
        )}
        {issue && (
          <Typography.Text type="danger" role="alert">
            {t(issue.key)}
          </Typography.Text>
        )}
      </div>
    </Card>
  );
}
