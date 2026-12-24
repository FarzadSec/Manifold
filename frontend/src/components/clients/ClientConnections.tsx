import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Alert, Button, Divider, Popconfirm, Tag, Tooltip } from 'antd';
import { WarningOutlined } from '@ant-design/icons';

import type { ClientLimits, ClientRefusal, DisconnectRequest } from '@/generated/types';
import './ClientConnections.css';

const PROTOCOL_NAMES: Record<string, string> = {
  openvpn: 'OpenVPN',
  l2tp: 'L2TP',
  browser: 'Browser',
  wireguard: 'WireGuard',
  subscription: 'SUB',
};

const REASON_KEYS: Record<ClientRefusal['reason'], string> = {
  userLimit: 'pages.clients.connections.reasonUserLimit',
  login: 'pages.clients.connections.reasonLogin',
  expired: 'pages.clients.connections.reasonExpired',
  quota: 'pages.clients.connections.reasonQuota',
  disabled: 'pages.clients.connections.reasonDisabled',
  devices: 'pages.clients.connections.reasonDevices',
  ipLimit: 'pages.clients.connections.reasonIpLimit',
  ipLimitOnly: 'pages.clients.connections.reasonIpLimitOnly',
};

interface ClientConnectionsProps {
  limits: ClientLimits;
  canDisconnect: boolean;
  disconnecting: string;
  formatDate: (ts: number) => string;
  onDisconnect: (session: DisconnectRequest) => void;
}

function ProtocolTag({ protocol }: { protocol: string }) {
  return <Tag color="blue">{PROTOCOL_NAMES[protocol] ?? protocol.toUpperCase()}</Tag>;
}

// Addresses read left to right in every language; a date follows the page.
function Fact({ label, value, ltr = false }: { label: string; value: ReactNode; ltr?: boolean }) {
  if (!value) return null;
  return (
    <span>
      {label}: {ltr ? <bdi dir="ltr">{value}</bdi> : value}
    </span>
  );
}

function placeOf(at: { inboundName: string; nodeName: string }): string {
  return [at.inboundName, at.nodeName].filter(Boolean).join(' · ');
}

export default function ClientConnections({
  limits,
  canDisconnect,
  disconnecting,
  formatDate,
  onDisconnect,
}: ClientConnectionsProps) {
  const { t } = useTranslation();
  return (
    <>
      <Divider>{t('pages.clients.connections.title')}</Divider>
      {limits.unanswered.length > 0 && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 8 }}
          title={t('pages.clients.connections.unanswered', {
            nodes: limits.unanswered.join(', '),
          })}
        />
      )}
      {limits.connections.length === 0 && (
        <div className="client-connection-facts">{t('pages.clients.connections.none')}</div>
      )}
      {limits.connections.map((session) => (
        <div key={`${session.node}/${session.id}`} className="client-connection">
          <ProtocolTag protocol={session.protocol} />
          <div className="client-connection-body">
            <div>
              {placeOf(session)}{' '}
              {session.gone && (
                <Tooltip title={t('pages.clients.connections.goneHint')}>
                  <Tag icon={<WarningOutlined aria-hidden />}>
                    {t('pages.clients.connections.gone')}
                  </Tag>
                </Tooltip>
              )}
            </div>
            <div className="client-connection-facts">
              <Fact
                label={t('pages.clients.connections.since')}
                value={formatDate(session.since)}
              />
              <Fact label={t('pages.clients.connections.from')} value={session.remote} ltr />
              <Fact label={t('pages.clients.connections.tunnel')} value={session.address} ltr />
            </div>
          </div>
          {canDisconnect && (
            <Popconfirm
              title={t('pages.clients.connections.endConfirm')}
              description={t('pages.clients.connections.endHint')}
              onConfirm={() => onDisconnect({ id: session.id, node: session.node })}
              okType="danger"
              okText={t('pages.clients.connections.end')}
              cancelText={t('cancel')}
            >
              <Button danger size="small" loading={disconnecting === session.id}>
                {t('pages.clients.connections.end')}
              </Button>
            </Popconfirm>
          )}
        </div>
      ))}
      {limits.refusals.length > 0 && (
        <>
          <Divider>{t('pages.clients.connections.refused')}</Divider>
          {limits.refusals.map((refusal) => (
            <div
              key={`${refusal.node}/${refusal.protocol}/${refusal.inboundName}/${refusal.reason}/${refusal.first}`}
              className="client-connection"
            >
              <ProtocolTag protocol={refusal.protocol} />
              <div className="client-connection-body">
                <div>{t(REASON_KEYS[refusal.reason])}</div>
                <div className="client-connection-facts">
                  {placeOf(refusal) && <bdi>{placeOf(refusal)}</bdi>}
                  <Fact
                    label={t('pages.clients.connections.last')}
                    value={formatDate(refusal.last)}
                  />
                  <Fact label={t('pages.clients.connections.attempts')} value={refusal.count} />
                  <Fact label={t('pages.clients.connections.from')} value={refusal.remote} ltr />
                </div>
              </div>
            </div>
          ))}
        </>
      )}
    </>
  );
}
