import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Alert, Button, Progress, Segmented, Space, Table, Tag, Typography } from 'antd';
import { ReloadOutlined } from '@ant-design/icons';

import { useAppStats } from '@/api/queries/useAppStats';
import type { AppConnStat } from '@/generated/types';
import { IntlUtil } from '@/utils';
import { countryFlag } from '@/pages/xray/outbounds/outbounds-tab-helpers';

const PERIODS = [1, 6, 24, 168] as const;

// Green from 90%, amber from 60%: below that most attempts on that path fail.
function rateColor(rate: number): string {
  if (rate >= 90) return '#52c41a';
  if (rate >= 60) return '#faad14';
  return '#ff4d4f';
}

export default function AppStatsTab({ enabled }: { enabled: boolean }) {
  const { t } = useTranslation();
  const [hours, setHours] = useState<number>(24);
  const { stats, loading, fetchError, refresh } = useAppStats(hours);

  // go-i18n reserves "other" as a plural form, so that network's key is "misc".
  const networkKey = (network: string) => (network === 'other' ? 'misc' : network);
  const networkName = (s: AppConnStat) =>
    [s.network ? t(`pages.settings.app.stats.networks.${networkKey(s.network)}`) : '', s.carrier]
      .filter(Boolean)
      .join(' · ') || '—';

  const columns = [
    {
      title: t('pages.settings.app.location'),
      key: 'location',
      render: (_: unknown, s: AppConnStat) => (
        <Space size={8}>
          <span aria-hidden style={{ fontSize: 18 }}>
            {countryFlag(s.countryCode)}
          </span>
          <Typography.Text strong>
            {s.location || t('pages.settings.app.stats.anyLocation')}
          </Typography.Text>
        </Space>
      ),
    },
    {
      title: t('protocol'),
      key: 'protocol',
      render: (_: unknown, s: AppConnStat) => <Tag>{s.protocol}</Tag>,
    },
    {
      title: t('pages.settings.app.stats.network'),
      key: 'network',
      render: (_: unknown, s: AppConnStat) => networkName(s),
    },
    {
      title: t('pages.settings.app.stats.attempts'),
      key: 'attempts',
      dataIndex: 'attempts',
      sorter: (a: AppConnStat, b: AppConnStat) => a.attempts - b.attempts,
    },
    {
      title: t('pages.settings.app.stats.successRate'),
      key: 'successRate',
      width: 200,
      sorter: (a: AppConnStat, b: AppConnStat) => a.successRate - b.successRate,
      render: (_: unknown, s: AppConnStat) => (
        <Progress
          percent={s.successRate}
          size="small"
          strokeColor={rateColor(s.successRate)}
          format={(p) => `${p}%`}
        />
      ),
    },
    {
      title: t('pages.settings.app.stats.avgTime'),
      key: 'avgMs',
      render: (_: unknown, s: AppConnStat) =>
        s.successes > 0 ? `${(s.avgMs / 1000).toFixed(1)} s` : '—',
    },
    {
      title: t('pages.settings.app.stats.topError'),
      key: 'topError',
      render: (_: unknown, s: AppConnStat) =>
        s.topError ? <Tag color="red">{s.topError}</Tag> : '—',
    },
    {
      title: t('pages.settings.app.stats.lastSeen'),
      key: 'lastAt',
      render: (_: unknown, s: AppConnStat) => IntlUtil.formatDate(s.lastAt),
    },
  ];

  return (
    <>
      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 16 }}
        title={t('pages.settings.app.stats.desc')}
      />
      {!enabled && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 16 }}
          title={t('pages.settings.app.stats.off')}
        />
      )}
      {fetchError && (
        <Alert type="error" showIcon style={{ marginBottom: 16 }} title={fetchError} />
      )}
      <Space style={{ marginBottom: 12 }} wrap>
        <Segmented
          aria-label={t('pages.settings.app.stats.period')}
          value={hours}
          onChange={(value) => setHours(Number(value))}
          options={PERIODS.map((h) => ({
            value: h,
            label: t(`pages.settings.app.stats.periods.h${h}`),
          }))}
        />
        <Button
          icon={<ReloadOutlined aria-hidden />}
          aria-label={t('refresh')}
          loading={loading}
          onClick={() => void refresh()}
        />
      </Space>
      <Table
        size="small"
        dataSource={stats}
        rowKey={(s) => `${s.locationId}-${s.protocol}-${s.network}-${s.carrier}`}
        pagination={{ pageSize: 50, hideOnSinglePage: true }}
        loading={loading && stats.length === 0}
        scroll={{ x: true }}
        columns={columns}
        locale={{ emptyText: t('pages.settings.app.stats.empty') }}
      />
    </>
  );
}
