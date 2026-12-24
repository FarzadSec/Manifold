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
  browser: 'Browser',
  mtproto: 'MTProto',
  masque: 'MASQUE',
  http: 'HTTP',
  mixed: 'Mixed',
  tunnel: 'Tunnel',
  tun: 'TUN',
};

export const protocolName = (protocol: string): string => PROTOCOL_NAMES[protocol] ?? protocol;
