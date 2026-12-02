import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router';
import { Button, Tooltip } from 'antd';

import { useSlimInbounds } from '@/api/queries/useSlimInbounds';
import { useTheme } from '@/hooks/useTheme';
import { OTHER_PROTOCOL_COLOR, protocolColor } from '@/theme/brand';
import { OTHER_PROTOCOL, protocolMix } from './protocolMix';
import type { ProtocolMixRow } from './protocolMix';

const PROTOCOL_NAMES: Record<string, string> = {
  vless: 'VLESS',
  vmess: 'VMess',
  trojan: 'Trojan',
  shadowsocks: 'Shadowsocks',
  wireguard: 'WireGuard',
  hysteria: 'Hysteria',
  openvpn: 'OpenVPN',
  amneziawg: 'AmneziaWG',
  tuic: 'TUIC',
  l2tp: 'L2TP',
  mtproto: 'MTProto',
  masque: 'MASQUE',
  http: 'HTTP',
  mixed: 'Mixed',
  tunnel: 'Tunnel',
  tun: 'TUN',
};

const protocolName = (protocol: string) => PROTOCOL_NAMES[protocol] ?? protocol;

// Running services split by protocol: one segmented bar sized by users, and the same
// numbers as a table, so the split never rests on colour alone.
export default function ProtocolMixPanel() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const { isDark } = useTheme();
  const { data } = useSlimInbounds();
  const mix = useMemo(() => protocolMix(data ?? []), [data]);
  if (!data) return null;

  const label = (row: ProtocolMixRow) =>
    row.protocol === OTHER_PROTOCOL
      ? t('pages.index.biz.otherProtocols')
      : protocolName(row.protocol);
  const color = (row: ProtocolMixRow) =>
    protocolColor(row.protocol, isDark) ?? OTHER_PROTOCOL_COLOR[isDark ? 'dark' : 'light'];
  const byUsers = mix.rows.some((row) => row.users > 0);
  const weight = (row: ProtocolMixRow) => (byUsers ? row.users : row.services);
  const counts = (row: ProtocolMixRow) =>
    `${label(row)}: ${row.services} ${t('menu.inbounds')}, ${row.users} ${t('pages.access.users')}`;

  return (
    <div className="ov-mix">
      <div className="ov-mix-title">{t('pages.index.biz.protocolMix')}</div>
      {mix.totalServices === 0 ? (
        <div className="ov-mix-empty">
          <span>{t('pages.index.biz.noServices')}</span>
          <Button size="small" onClick={() => void navigate('/inbounds')}>
            {t('menu.inbounds')}
          </Button>
        </div>
      ) : (
        <>
          <div className="ov-mix-bar" aria-hidden>
            {mix.rows
              .filter((row) => weight(row) > 0)
              .map((row) => (
                <Tooltip key={row.protocol} title={counts(row)}>
                  <span
                    className="ov-mix-seg"
                    style={{ flexGrow: weight(row), background: color(row) }}
                  />
                </Tooltip>
              ))}
          </div>
          <table className="ov-mix-table">
            <thead>
              <tr>
                <th scope="col">{t('protocol')}</th>
                <th scope="col">{t('menu.inbounds')}</th>
                <th scope="col">{t('pages.access.users')}</th>
              </tr>
            </thead>
            <tbody>
              {mix.rows.map((row) => (
                <tr key={row.protocol}>
                  <th scope="row">
                    <span className="ov-mix-swatch" style={{ background: color(row) }} />
                    <span className="ov-mix-name">{label(row)}</span>
                    {row.folded.length > 0 && (
                      <span className="ov-mix-folded">
                        {row.folded.map(protocolName).join(', ')}
                      </span>
                    )}
                  </th>
                  <td>{row.services.toLocaleString()}</td>
                  <td>{row.users.toLocaleString()}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </>
      )}
    </div>
  );
}
