import { useTranslation } from 'react-i18next';
import { Badge, Card, Space, Table, Tag, Typography, theme } from 'antd';
import { ApartmentOutlined, NodeIndexOutlined, SwapOutlined } from '@ant-design/icons';

import type { TunnelGroupView, TunnelView } from '@/generated/types';
import { healthPalette, portMap, type PortRow, type PortSource } from './relayModel';

interface PortMapCardProps {
  tunnels: TunnelView[];
  groups: TunnelGroupView[];
  onSelectTunnel: (id: number) => void;
}

const SOURCE_ICON: Record<PortSource, typeof SwapOutlined> = {
  forward: SwapOutlined,
  group: ApartmentOutlined,
  carrier: NodeIndexOutlined,
};

// Which public port of this relay goes where, so a firewall rule or a clash is seen at once.
export default function PortMapCard({ tunnels, groups, onSelectTunnel }: PortMapCardProps) {
  const { t } = useTranslation();
  const { token } = theme.useToken();
  const palette = healthPalette(token);
  const rows = portMap(tunnels, groups);

  return (
    <Card size="small" className="relay-card" title={t('pages.relay.ports.title')}>
      <Table<PortRow>
        rowKey="key"
        size="small"
        pagination={false}
        scroll={{ x: 'max-content' }}
        dataSource={rows}
        locale={{ emptyText: t('pages.relay.ports.empty') }}
        onRow={(row) =>
          row.tunnelId
            ? { onClick: () => onSelectTunnel(row.tunnelId!), style: { cursor: 'pointer' } }
            : {}
        }
        columns={[
          {
            title: t('pages.relay.ports.port'),
            key: 'listen',
            render: (_, row) => <Typography.Text code>{row.listen || '—'}</Typography.Text>,
          },
          {
            title: t('pages.relay.ports.proto'),
            key: 'proto',
            render: (_, row) => (
              <Tag>{row.proto === 'both' ? 'TCP+UDP' : row.proto.toUpperCase()}</Tag>
            ),
          },
          {
            title: t('pages.relay.ports.via'),
            key: 'via',
            render: (_, row) => {
              const Icon = SOURCE_ICON[row.source];
              return (
                <Space size={6}>
                  <Icon aria-hidden />
                  <span>{row.name}</span>
                  <Typography.Text type="secondary">
                    {t(`pages.relay.ports.source.${row.source}`)}
                  </Typography.Text>
                </Space>
              );
            },
          },
          {
            title: t('pages.relay.ports.target'),
            key: 'target',
            responsive: ['sm'],
            render: (_, row) => row.target,
          },
          {
            title: t('pages.tunnels.state'),
            key: 'state',
            render: (_, row) => (
              <Badge color={palette[row.health]} text={t(`pages.tunnels.states.${row.health}`)} />
            ),
          },
        ]}
      />
    </Card>
  );
}
