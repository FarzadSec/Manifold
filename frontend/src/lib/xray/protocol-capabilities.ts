// Pure-function ports of the legacy Inbound class capability predicates
// (canEnableTls, canEnableReality, canEnableTlsFlow, canEnableStream,
// canEnableVisionSeed, isSS2022). Each accepts the minimal
// slice of an InboundFormValues it needs, so the same predicate can be
// called against a partial-row, a full form value, or a hand-built test
// fixture without the caller projecting a whole object.

import { Protocols } from '@/schemas/primitives';

const TLS_ELIGIBLE_PROTOCOLS = ['vmess', 'vless', 'trojan', 'shadowsocks'];
const TLS_NETWORKS = ['tcp', 'ws', 'http', 'grpc', 'httpupgrade', 'xhttp'];
const REALITY_ELIGIBLE_PROTOCOLS = ['vless', 'trojan'];
const REALITY_NETWORKS = ['tcp', 'http', 'grpc', 'xhttp'];
const STREAM_PROTOCOLS = [
  'vmess',
  'vless',
  'trojan',
  'shadowsocks',
  'hysteria',
  'wireguard',
  'tunnel',
  'masque',
];
const VISION_FLOW = 'xtls-rprx-vision';
// Not part of the product: an inbound made before still opens, a new one cannot be made.
const RETIRED_INBOUND_PROTOCOLS: readonly string[] = [Protocols.AMNEZIAWG];
const SS_2022_PREFIX = '2022';

// Protocols the panel serves with a system program of their own, which may not be installed.
const NATIVE_ENGINE_PROTOCOLS: readonly string[] = [
  Protocols.OPENVPN,
  Protocols.WIREGUARD,
  Protocols.L2TP,
  Protocols.BROWSER,
];

export function hasNativeEngine(protocol: string): boolean {
  return NATIVE_ENGINE_PROTOCOLS.includes(protocol);
}

// inboundProtocolChoices lists what the inbound form offers; current is the
// protocol of the inbound being edited, or '' for a new one.
export function inboundProtocolChoices(current: string): string[] {
  return Object.values(Protocols).filter(
    (protocol) => protocol === current || !RETIRED_INBOUND_PROTOCOLS.includes(protocol),
  );
}

export interface CapabilityProtocolSlice {
  protocol: string;
  settings?: { encryption?: string; decryption?: string };
  streamSettings?: { network?: string; security?: string };
}

export interface CapabilityVlessSlice extends CapabilityProtocolSlice {
  settings?: {
    encryption?: string;
    decryption?: string;
    clients?: { flow?: string }[];
  };
}

export interface CapabilityShadowsocksSlice extends CapabilityProtocolSlice {
  settings?: { encryption?: string; method?: string };
}

export function canEnableTls(values: CapabilityProtocolSlice): boolean {
  if (values.protocol === 'hysteria' || values.protocol === 'masque') return true;
  if (!TLS_ELIGIBLE_PROTOCOLS.includes(values.protocol)) return false;
  return TLS_NETWORKS.includes(values.streamSettings?.network ?? '');
}

// An XDRIVE outbound's tlsSettings shape only its HTTPS calls to the storage API (SNI, uTLS
// fingerprint); xray-core 26.10.10 reads them on the dial side, never on a listener.
export function canEnableOutboundTls(values: CapabilityProtocolSlice): boolean {
  if (canEnableTls(values)) return true;
  return (
    TLS_ELIGIBLE_PROTOCOLS.includes(values.protocol) && values.streamSettings?.network === 'xdrive'
  );
}

export function canEnableReality(values: CapabilityProtocolSlice): boolean {
  if (!REALITY_ELIGIBLE_PROTOCOLS.includes(values.protocol)) return false;
  return REALITY_NETWORKS.includes(values.streamSettings?.network ?? '');
}

// VLESS encryption (vlessenc / ML-KEM) is on when encryption or decryption holds
// a generated value (e.g. "mlkem768x25519plus.native.0rtt.<key>") rather than
// the "none"/"" sentinel. The value is never the literal "vlessenc" (that is the
// `xray vlessenc` subcommand). decryption is the server-side value; encryption is
// stored for link generation — either being set means it is on.
function hasVlessEncryption(settings: CapabilityProtocolSlice['settings']): boolean {
  const isSet = (v?: string) => v != null && v !== '' && v !== 'none';
  return isSet(settings?.encryption) || isSet(settings?.decryption);
}

// xray-core 26.10.17 (#7182) refuses a VLESS flow on XDRIVE, encrypted or not.
export function canEnableTlsFlow(values: CapabilityProtocolSlice): boolean {
  if (values.protocol !== 'vless') return false;
  const network = values.streamSettings?.network;
  const security = values.streamSettings?.security;

  if (network === 'xdrive') return false;

  // Classic XTLS Vision: raw TCP carried over TLS or REALITY.
  if (network === 'tcp' && (security === 'tls' || security === 'reality')) return true;

  // xray-core runs Vision inside VLESS encryption (encryption.CommonConn) on any transport.
  return hasVlessEncryption(values.settings);
}

export function canEnableStream(values: { protocol: string }): boolean {
  return STREAM_PROTOCOLS.includes(values.protocol);
}

// These are served by a process or interface of their own, not by Xray, so
// the Xray sniffing block does not apply. Every other inbound supports it.
export function canEnableSniffing(values: { protocol: string }): boolean {
  return !['mtproto', 'amneziawg', 'tuic', 'openvpn', 'wireguard', 'l2tp', 'browser'].includes(
    values.protocol,
  );
}

// The IP limit counts the addresses Xray and kernel AmneziaWG report; these engines report none.
export function countsClientIps(protocol: string): boolean {
  return !['mtproto', 'tuic', 'openvpn', 'wireguard', 'l2tp', 'browser'].includes(protocol);
}

// The user limit's seat ledger: OpenVPN, L2TP and the browser proxy refuse a login, WireGuard holds a full account's peers off.
export function countsClientSessions(protocol: string): boolean {
  return (
    protocol === Protocols.OPENVPN ||
    protocol === Protocols.L2TP ||
    protocol === Protocols.BROWSER ||
    protocol === Protocols.WIREGUARD
  );
}

// Vision seed applies only when XTLS Vision (TCP/TLS) flow is selected
// AND at least one VLESS client uses the vision flow. Excludes UDP variant.
export function canEnableVisionSeed(values: CapabilityVlessSlice): boolean {
  if (!canEnableTlsFlow(values)) return false;
  const clients = values.settings?.clients;
  if (!Array.isArray(clients)) return false;
  return clients.some((c) => c?.flow === VISION_FLOW);
}

export function isSS2022(values: CapabilityShadowsocksSlice): boolean {
  const method = values.protocol === 'shadowsocks' ? (values.settings?.method ?? '') : '';
  return method.substring(0, 4) === SS_2022_PREFIX;
}
