import { useEffect, useMemo, useRef, useState } from 'react';
import type { KeyboardEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { theme } from 'antd';

import type { TunnelGroupView, TunnelView } from '@/generated/types';
import { SizeFormatter } from '@/utils';
import {
  buildTopology,
  edgeLabel,
  healthOf,
  healthOfState,
  pathSummary,
  healthPalette,
  type Health,
  type PeerNode,
} from './relayModel';

export interface Rate {
  rx: number;
  tx: number;
}

interface RelayTopologyProps {
  tunnels: TunnelView[];
  groups: TunnelGroupView[];
  rates: Map<number, Rate>;
  relayLabel: string;
  compact?: boolean;
  onSelectTunnel: (id: number) => void;
  onSelectPeer: (key: string) => void;
}

const FALLBACK_WIDTH = 760;
const PEER_R = 20;
const RELAY_R = 34;

function useWidth<T extends HTMLElement>() {
  const ref = useRef<T>(null);
  const [width, setWidth] = useState(0);
  useEffect(() => {
    const el = ref.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver((entries) => {
      const w = Math.round(entries[0]?.contentRect.width ?? 0);
      if (w > 0) setWidth(w);
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  return { ref, width };
}

// Log scale: a 1 KB/s link stays visible next to a 100 MB/s one; at least 1 MB/s is the reference.
export function edgeWidth(rate: number, maxRate: number): number {
  const ref = Math.max(maxRate, 1024 * 1024);
  if (rate <= 0) return 2;
  return 2 + (6 * Math.log1p(rate)) / Math.log1p(ref);
}

// Busier links flow faster, from about 2.6 s per cycle when idle down to 0.5 s.
function flowSeconds(rate: number): number {
  return Math.max(0.5, 2.6 - Math.log10(1 + rate / 1024) * 0.5);
}

function onActivate(fn: () => void) {
  return (e: KeyboardEvent) => {
    if (e.key === 'Enter' || e.key === ' ') {
      e.preventDefault();
      fn();
    }
  };
}

function short(text: string, max: number): string {
  return text.length > max ? `${text.slice(0, max - 1)}…` : text;
}

interface Placed {
  peer: PeerNode;
  x: number;
  y: number;
  angle: number;
}

export default function RelayTopology({
  tunnels,
  groups,
  rates,
  relayLabel,
  compact = false,
  onSelectTunnel,
  onSelectPeer,
}: RelayTopologyProps) {
  const { t } = useTranslation();
  const { token } = theme.useToken();
  const palette = healthPalette(token);
  const { ref, width: measured } = useWidth<HTMLDivElement>();
  const topology = useMemo(() => buildTopology(tunnels, groups), [tunnels, groups]);

  const width = measured || FALLBACK_WIDTH;
  const n = topology.peers.length;
  const height = Math.min(640, (compact ? 340 : 420) + Math.max(0, n - 8) * 16);
  const cx = width / 2;
  const cy = height / 2;
  const rx = Math.max(90, width / 2 - (compact ? 72 : 120));
  const ry = Math.max(90, height / 2 - 60);

  const angleAt = (i: number) => (n <= 2 ? i * Math.PI : -Math.PI / 2 + (i * 2 * Math.PI) / n);
  const point = (a: number, grow = 0) => ({
    x: cx + (rx + grow) * Math.cos(a),
    y: cy + (ry + grow) * Math.sin(a),
  });
  const placed: Placed[] = topology.peers.map((peer, i) => ({
    peer,
    angle: angleAt(i),
    ...point(angleAt(i)),
  }));
  const byKey = new Map(placed.map((p) => [p.peer.key, p]));

  const maxRate = Math.max(0, ...[...rates.values()].map((r) => r.rx + r.tx));
  const edgeCount = tunnels.length;
  const showEdgeLabels = !compact || edgeCount <= 6;

  const healthName = (h: Health) => t(`pages.tunnels.states.${h}`);

  return (
    <div ref={ref} className="relay-topology">
      <svg
        width="100%"
        height={height}
        viewBox={`0 0 ${width} ${height}`}
        role="group"
        aria-label={t('pages.relay.topology.label', { count: n })}
      >
        {topology.clusters.map((cluster) => {
          const members = cluster.peerKeys.map((k) => byKey.get(k)).filter((p): p is Placed => !!p);
          if (members.length === 0) return null;
          const step = n > 1 ? (2 * Math.PI) / Math.max(n, 3) : Math.PI;
          const pad = Math.min(0.3, step * 0.35);
          const from = members[0].angle - pad;
          const to = members[members.length - 1].angle + pad;
          const pts = Array.from({ length: 24 }, (_, i) => point(from + ((to - from) * i) / 23));
          const d = pts
            .map((p, i) => `${i ? 'L' : 'M'}${p.x.toFixed(1)},${p.y.toFixed(1)}`)
            .join(' ');
          const mid = point((from + to) / 2, compact ? 34 : 44);
          const live = cluster.active.length;
          return (
            <g key={`g${cluster.group.id}`} className="relay-cluster">
              <path
                d={d}
                fill="none"
                stroke={token.colorPrimary}
                strokeOpacity={cluster.group.enable ? 0.1 : 0.05}
                strokeWidth={compact ? 52 : 64}
                strokeLinecap="round"
              />
              <text
                x={mid.x}
                y={Math.min(height - 6, Math.max(14, mid.y))}
                textAnchor="middle"
                className="relay-cluster-label"
                fill={token.colorPrimary}
              >
                {`${cluster.group.name} · ${t(`pages.relay.topology.mode.${cluster.group.mode === 'failover' ? 'failover' : 'balance'}`)} ${live}/${cluster.group.members.length}`}
              </text>
            </g>
          );
        })}

        {placed.map(({ peer, x, y }) =>
          peer.tunnels.map((tun, j) => {
            const k = peer.tunnels.length;
            const offset = (j - (k - 1) / 2) * 26;
            const dx = x - cx;
            const dy = y - cy;
            const len = Math.hypot(dx, dy) || 1;
            const nx = -dy / len;
            const ny = dx / len;
            const mx = (cx + x) / 2;
            const my = (cy + y) / 2;
            const c = { x: mx + nx * offset * 2, y: my + ny * offset * 2 };
            const d = `M${cx},${cy} Q${c.x.toFixed(1)},${c.y.toFixed(1)} ${x.toFixed(1)},${y.toFixed(1)}`;
            const label = { x: mx + nx * offset, y: my + ny * offset };
            const health = healthOf(tun);
            const color = palette[health];
            const rate = rates.get(tun.id);
            const total = rate ? rate.rx + rate.tx : 0;
            const w = edgeWidth(total, maxRate);
            const flowing = total > 0 && (health === 'up' || health === 'degraded');
            const text = edgeLabel(tun);
            const paths = tun.status?.paths ?? [];
            const breakdown = pathSummary(tun.status, (state) =>
              t(`pages.tunnels.states.${state}`),
            );
            const textW = text.length * 6.8;
            const pillW = textW + 16 + paths.length * 9;
            const describe = `${tun.name} · ${text} · ${healthName(health)}${
              breakdown ? ` · ${breakdown}` : ''
            }${
              rate
                ? ` · ↓ ${SizeFormatter.speedFormat(rate.rx)} ↑ ${SizeFormatter.speedFormat(rate.tx)}`
                : ''
            }`;
            return (
              <g
                key={`e${tun.id}`}
                className="relay-edge"
                data-tunnel={tun.id}
                data-health={health}
                role="button"
                tabIndex={0}
                aria-label={describe}
                onClick={() => onSelectTunnel(tun.id)}
                onKeyDown={onActivate(() => onSelectTunnel(tun.id))}
              >
                <title>{describe}</title>
                <path
                  className="relay-edge-line"
                  d={d}
                  fill="none"
                  stroke={color}
                  strokeWidth={w}
                  strokeOpacity={health === 'disabled' ? 0.5 : 0.85}
                  strokeDasharray={
                    health === 'disabled' || health === 'connecting' ? '5 5' : undefined
                  }
                  strokeLinecap="round"
                />
                {flowing && (
                  <path
                    className={`relay-flow ${rate && rate.rx > rate.tx ? 'relay-flow-in' : ''}`}
                    d={d}
                    fill="none"
                    stroke={token.colorBgContainer}
                    strokeOpacity={0.85}
                    strokeWidth={Math.max(1.5, w * 0.45)}
                    strokeDasharray="1 11"
                    strokeLinecap="round"
                    style={{ animationDuration: `${flowSeconds(total).toFixed(2)}s` }}
                  />
                )}
                <path
                  d={d}
                  fill="none"
                  stroke="transparent"
                  strokeWidth={16}
                  className="relay-hit"
                />
                {showEdgeLabels && (
                  <g transform={`translate(${label.x.toFixed(1)},${label.y.toFixed(1)})`}>
                    <rect
                      x={-pillW / 2}
                      y={-9}
                      width={pillW}
                      height={18}
                      rx={9}
                      fill={token.colorBgElevated}
                      stroke={color}
                      strokeOpacity={0.6}
                    />
                    <text
                      className="relay-edge-label"
                      textAnchor="middle"
                      x={-(paths.length * 9) / 2}
                      y={4}
                      fill={token.colorText}
                    >
                      {text}
                    </text>
                    {paths.map((p, k) => (
                      <circle
                        key={p.proto}
                        className="relay-path-dot"
                        data-proto={p.proto}
                        cx={-pillW / 2 + 8 + textW + 4 + k * 9}
                        cy={0}
                        r={3}
                        fill={palette[healthOfState(true, p.state)]}
                      />
                    ))}
                  </g>
                )}
              </g>
            );
          }),
        )}

        <g className="relay-node relay-self">
          <circle cx={cx} cy={cy} r={RELAY_R + 12} fill={token.colorPrimary} fillOpacity={0.12} />
          <circle cx={cx} cy={cy} r={RELAY_R} fill={token.colorPrimary} />
          <text
            x={cx}
            y={cy + 4}
            textAnchor="middle"
            className="relay-self-text"
            fill={token.colorTextLightSolid}
          >
            {t('pages.relay.topology.relay')}
          </text>
          <text
            x={cx}
            y={cy + RELAY_R + 26}
            textAnchor="middle"
            className="relay-node-label"
            fill={token.colorText}
          >
            {short(relayLabel, 28)}
          </text>
        </g>

        {placed.map(({ peer, x, y }) => {
          const color = palette[peer.health];
          // On a narrow screen a label beside a node runs off the card, so it goes under it.
          const side = compact ? 'middle' : x > cx + 8 ? 'start' : x < cx - 8 ? 'end' : 'middle';
          const lx = side === 'start' ? x + PEER_R + 8 : side === 'end' ? x - PEER_R - 8 : x;
          const ly = side === 'middle' ? (y < cy ? y - PEER_R - 18 : y + PEER_R + 18) : y - 2;
          const title = peer.host || peer.tunnels[0].name;
          const subtitle = peer.host
            ? peer.tunnels.map((x) => x.name).join(', ')
            : t('pages.relay.topology.waiting');
          return (
            <g
              key={peer.key}
              className="relay-node relay-peer"
              data-peer={peer.key}
              data-health={peer.health}
              role="button"
              tabIndex={0}
              aria-label={`${title} · ${healthName(peer.health)}`}
              onClick={() => onSelectPeer(peer.key)}
              onKeyDown={onActivate(() => onSelectPeer(peer.key))}
            >
              {peer.health === 'down' && (
                <circle
                  cx={x}
                  cy={y}
                  r={PEER_R + 4}
                  fill="none"
                  stroke={color}
                  className="relay-pulse"
                />
              )}
              <circle
                cx={x}
                cy={y}
                r={PEER_R}
                fill={token.colorBgElevated}
                stroke={color}
                strokeWidth={3}
              />
              <text
                x={x}
                y={y + 4}
                textAnchor="middle"
                className="relay-peer-count"
                fill={token.colorText}
              >
                {peer.tunnels.length}
              </text>
              <text
                x={lx}
                y={ly}
                textAnchor={side}
                className="relay-node-label"
                fill={token.colorText}
              >
                {short(title, compact ? 16 : 26)}
              </text>
              <text
                x={lx}
                y={ly + 14}
                textAnchor={side}
                className="relay-node-sub"
                fill={token.colorTextTertiary}
              >
                {short(subtitle, compact ? 18 : 30)}
              </text>
            </g>
          );
        })}
      </svg>
      <div className="relay-legend">
        {(['up', 'degraded', 'down', 'connecting', 'disabled'] as Health[]).map((h) => (
          <span key={h} className="relay-legend-item">
            <span className="relay-legend-dot" style={{ background: palette[h] }} />
            {healthName(h)}
          </span>
        ))}
        <span className="relay-legend-item relay-legend-note">
          {t('pages.relay.topology.widthHint')}
        </span>
      </div>
    </div>
  );
}
