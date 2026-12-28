import { useCallback, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Alert,
  Button,
  Card,
  Col,
  Dropdown,
  Empty,
  Popconfirm,
  Row,
  Segmented,
  Select,
  Space,
  Spin,
  Tag,
  Typography,
} from 'antd';
import { PlusOutlined, RollbackOutlined, SaveOutlined, UndoOutlined } from '@ant-design/icons';

import { withBasePath } from '@/api/http-init';
import { useSubGuide } from '@/api/queries/useSubGuide';
import type { GuideBlock } from '@/generated/types';
import {
  GUIDE_BLOCK_TYPES,
  guideBlockIssues,
  moveItem,
  newGuideBlock,
} from '@/lib/subGuide/blocks';
import type { AllSetting } from '@/models/setting';
import SubGuideBlocks from '@/pages/sub/SubGuideBlocks';
import { PLATFORM_ICONS } from '@/pages/sub/SubGuideSection';
import {
  GUIDE_PLATFORMS,
  SUB_TABS,
  type GuidePlatform,
  type SubTab,
} from '@/pages/sub/subPageModel';
import GuideBlockEditor from './GuideBlockEditor';
import GuideMediaLibrary from './GuideMediaLibrary';
import './SubscriptionGuideTab.css';

interface SubscriptionGuideTabProps {
  allSetting: AllSetting;
  updateSetting: (patch: Partial<AllSetting>) => void;
}

type GuideLang = 'fa' | 'en';
const LANGS: { value: GuideLang; label: string }[] = [
  { value: 'fa', label: 'فارسی' },
  { value: 'en', label: 'English' },
];

const mediaUrl = (name: string) => withBasePath(`/panel/api/subGuide/media/${name}`);

export default function SubscriptionGuideTab({
  allSetting,
  updateSetting,
}: SubscriptionGuideTabProps) {
  const { t } = useTranslation();
  const { view, loading, fetchError, saving, uploading, save, reset, upload, removeMedia } =
    useSubGuide();
  const [tab, setTab] = useState<SubTab>('v2ray');
  const [platform, setPlatform] = useState<GuidePlatform>('android');
  const [lang, setLang] = useState<GuideLang>('fa');
  const [drafts, setDrafts] = useState<Record<string, GuideBlock[]>>({});

  const key = `${tab}/${platform}/${lang}`;
  const section = view.sections.find(
    (s) => s.tab === tab && s.platform === platform && s.lang === lang,
  );
  const dirty = key in drafts;
  const blocks = useMemo(() => drafts[key] ?? section?.blocks ?? [], [drafts, key, section]);
  const issues = useMemo(() => guideBlockIssues(blocks), [blocks]);
  const hasIssues = Object.keys(issues).length > 0;
  const dir = lang === 'fa' ? 'rtl' : 'ltr';

  const edit = useCallback(
    (next: GuideBlock[]) => setDrafts((all) => ({ ...all, [key]: next })),
    [key],
  );
  const dropDraft = () =>
    setDrafts((all) => {
      const next = { ...all };
      delete next[key];
      return next;
    });

  const onSave = async () => {
    const msg = await save({ tab, platform, lang, blocks });
    if (msg?.success) dropDraft();
  };
  const onReset = async () => {
    const msg = await reset({ tab, platform, lang });
    if (msg?.success) dropDraft();
  };

  const tabOptions = SUB_TABS.map((value) => ({ value, label: t(`subscription.tabs.${value}`) }));
  const platformOptions = GUIDE_PLATFORMS.map((value) => ({
    value,
    label: (
      <Space size={6}>
        {PLATFORM_ICONS[value]}
        {t(`subscription.platforms.${value}`)}
      </Space>
    ),
  }));

  return (
    <Space direction="vertical" size={16} className="guide-editor">
      <Card>
        <Typography.Title level={5} className="guide-editor-title">
          {t('pages.settings.guide.title')}
        </Typography.Title>
        <Typography.Paragraph type="secondary">
          {t('pages.settings.guide.desc')}
        </Typography.Paragraph>
        {fetchError && <Alert type="error" showIcon title={fetchError} />}
        <div className="guide-editor-pickers">
          <label className="guide-picker">
            <span>{t('pages.settings.guide.tab')}</span>
            <Select<SubTab>
              value={tab}
              options={tabOptions}
              onChange={setTab}
              className="guide-tab-select"
            />
          </label>
          <div className="guide-picker">
            <span>{t('pages.settings.guide.platform')}</span>
            <Segmented<GuidePlatform>
              value={platform}
              onChange={setPlatform}
              options={platformOptions}
            />
          </div>
          <div className="guide-picker">
            <span>{t('pages.settings.guide.language')}</span>
            <Segmented<GuideLang> value={lang} onChange={setLang} options={LANGS} />
          </div>
        </div>
        <Space size={8} className="guide-editor-state">
          {section?.custom ? (
            <Tag color="blue">{t('pages.settings.guide.custom')}</Tag>
          ) : (
            <Tag>{t('pages.settings.guide.default')}</Tag>
          )}
          {dirty && <Tag color="orange">{t('pages.settings.guide.unsaved')}</Tag>}
        </Space>
      </Card>

      <Spin spinning={loading && view.sections.length === 0} aria-live="off">
        <Row gutter={[16, 16]}>
          <Col xs={24} lg={13}>
            <Space direction="vertical" size={12} className="guide-editor-blocks">
              {blocks.length === 0 && <Empty description={t('pages.settings.guide.empty')} />}
              {blocks.map((block, i) => (
                <GuideBlockEditor
                  key={`${key}-${i}`}
                  block={block}
                  index={i}
                  count={blocks.length}
                  dir={dir}
                  media={view.media}
                  issue={issues[i]}
                  onChange={(next) => edit(blocks.map((b, j) => (j === i ? next : b)))}
                  onMove={(to) => edit(moveItem(blocks, i, to))}
                  onRemove={() => edit(blocks.filter((_, j) => j !== i))}
                />
              ))}
              <Dropdown
                trigger={['click']}
                menu={{
                  items: GUIDE_BLOCK_TYPES.map((type) => ({
                    key: type,
                    label: t(`pages.settings.guide.types.${type}`),
                  })),
                  onClick: ({ key: type }) =>
                    edit([...blocks, newGuideBlock(type as (typeof GUIDE_BLOCK_TYPES)[number])]),
                }}
              >
                <Button block icon={<PlusOutlined aria-hidden />}>
                  {t('pages.settings.guide.addBlock')}
                </Button>
              </Dropdown>
              <div className="guide-editor-actions">
                <Button
                  type="primary"
                  icon={<SaveOutlined aria-hidden />}
                  disabled={!dirty || hasIssues}
                  loading={saving}
                  onClick={onSave}
                >
                  {t('pages.settings.guide.save')}
                </Button>
                <Button icon={<UndoOutlined aria-hidden />} disabled={!dirty} onClick={dropDraft}>
                  {t('pages.settings.guide.discard')}
                </Button>
                <Popconfirm
                  title={t('pages.settings.guide.resetConfirm')}
                  onConfirm={onReset}
                  disabled={!section?.custom}
                >
                  <Button icon={<RollbackOutlined aria-hidden />} disabled={!section?.custom}>
                    {t('pages.settings.guide.reset')}
                  </Button>
                </Popconfirm>
              </div>
            </Space>
          </Col>
          <Col xs={24} lg={11}>
            <div className="guide-preview-wrap">
              <Typography.Text type="secondary">
                {t('pages.settings.guide.preview')}
              </Typography.Text>
              <div className="guide-preview" dir={dir} data-testid="guide-preview">
                <SubGuideBlocks blocks={blocks} dir={dir} lang={lang} mediaUrl={mediaUrl} />
              </div>
            </div>
          </Col>
        </Row>
      </Spin>

      <GuideMediaLibrary
        media={view.media}
        maxUploadMB={allSetting.subGuideMaxUploadMB}
        onMaxUploadChange={(mb) => updateSetting({ subGuideMaxUploadMB: mb })}
        uploading={uploading}
        onUpload={(file) => void upload(file)}
        onDelete={(name) => void removeMedia(name)}
        mediaUrl={mediaUrl}
      />
    </Space>
  );
}
