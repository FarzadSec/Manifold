import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Card, Space, Steps, Typography } from 'antd';
import {
  ExperimentOutlined,
  ImportOutlined,
  KeyOutlined,
  NodeIndexOutlined,
  PlusOutlined,
} from '@ant-design/icons';

interface RelayOnboardingProps {
  onToken: () => void;
  onImport: () => void;
  onBench: () => void;
  onAdd: () => void;
}

// A fresh relay has nothing to draw yet: it shows how a panel pairs with it instead.
export default function RelayOnboarding({
  onToken,
  onImport,
  onBench,
  onAdd,
}: RelayOnboardingProps) {
  const { t, i18n } = useTranslation();
  // The panel stays left to right; a sentence in Persian or Arabic still reads in its own order.
  const dir = i18n.dir();
  const step = (text: string, action: ReactNode) => (
    <Space orientation="vertical" size={8} style={{ width: '100%', paddingBottom: 8 }}>
      <Typography.Text type="secondary" dir={dir}>
        {text}
      </Typography.Text>
      {action}
    </Space>
  );
  return (
    <Card
      size="small"
      className="relay-card relay-onboarding"
      title={
        <Space size={8}>
          <NodeIndexOutlined aria-hidden />
          {t('pages.relay.onboarding.title')}
        </Space>
      }
    >
      <Typography.Paragraph dir={dir}>{t('pages.relay.onboarding.intro')}</Typography.Paragraph>
      <Steps
        orientation="vertical"
        size="small"
        current={-1}
        items={[
          {
            title: t('pages.relay.onboarding.tokenTitle'),
            content: step(
              t('pages.relay.onboarding.tokenText'),
              <Button type="primary" icon={<KeyOutlined aria-hidden />} onClick={onToken}>
                {t('pages.relay.actions.token')}
              </Button>,
            ),
          },
          {
            title: t('pages.relay.onboarding.panelTitle'),
            content: step(t('pages.relay.onboarding.panelText'), null),
          },
          {
            title: t('pages.relay.onboarding.codeTitle'),
            content: step(
              t('pages.relay.onboarding.codeText'),
              <Space wrap>
                <Button icon={<ImportOutlined aria-hidden />} onClick={onImport}>
                  {t('pages.tunnels.importCode')}
                </Button>
                <Button icon={<PlusOutlined aria-hidden />} onClick={onAdd}>
                  {t('pages.tunnels.add')}
                </Button>
              </Space>,
            ),
          },
          {
            title: t('pages.relay.onboarding.benchTitle'),
            content: step(
              t('pages.relay.onboarding.benchText'),
              <Button icon={<ExperimentOutlined aria-hidden />} onClick={onBench}>
                {t('pages.relay.actions.bench')}
              </Button>,
            ),
          },
        ]}
      />
    </Card>
  );
}
