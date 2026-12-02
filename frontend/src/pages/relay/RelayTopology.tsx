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
  const { t, i18n } = useTranslation();
  // The panel stays left to right; a sentence in Persian or Arabic still reads in its own order.
  const dir = i18n.dir();
  const { token } = theme.useToken();
  const palette = healthPalette(token);
  const { ref, width: measured } = useWidth<HTMLDivElement>();
  const topology = useMemo(() => buildTopology(tunnels, groups), [tunnels, groups]);

  const width = measured || FALLBACK_WIDTH;
  const n = topology.peers.length;
  const height = Math.min(640, (compact ? 380 : 420) + Math.max(0, n - 8) * 16);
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

  const groupColors = [
    token.colorPrimary,
    token.purple,
    token.cyan,
    token.magenta,
    token.gold,
    token.lime,
  ];
  const maxRate = Math.max(0, ...[...rates.values()].map((r) => r.rx + r.tx));
  const edgeCount = tunnels.length;
  // On a phone the labels crowd the relay; a tap on an edge names it instead.
  const showEdgeLabels = !compact || edgeCount <= 3;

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
        {topology.clusters.map((cluster, k) => {
          const color = groupColors[k % groupColors.length];
          const memberIdx = placed
            .map((p, i) => (cluster.peerKeys.includes(p.peer.key) ? i : -1))
            .filter((i) => i >= 0);
          // Servers side by side in the ring are joined by a band, so a group reads as one shape.
          const joined = memberIdx.filter((i) => {
            const next = (i + 1) % n;
            if (next === i || (n === 2 && i === 1)) return false;
            return memberIdx.includes(next);
          });
          return (
            <g key={`g${cluster.group.id}`} className="relay-cluster" data-group={cluster.group.id}>
              {joined.map((i) => {
                const from = placed[i].angle;
                const to = from + (2 * Math.PI) / Math.max(n, 2);
                const pts = Array.from({ length: 16 }, (_, j) =>
                  point(from + ((to - from) * j) / 15),
                );
                const d = pts
                  .map((p, j) => `${j ? 'L' : 'M'}${p.x.toFixed(1)},${p.y.toFixed(1)}`)
                  .join(' ');
                return (
                  <path
                    key={i}
                    d={d}
                    fill="none"
                    stroke={color}
                    strokeOpacity={cluster.group.enable ? 0.12 : 0.05}
                    strokeWidth={(compact ? 36 : 44) + k * 12}
                    strokeLinecap="round"
                  />
                );
              })}
              {memberIdx.map((i) => {
                const { peer, x, y } = placed[i];
                const member = peer.tunnels.some((tun) => cluster.group.members.includes(tun.id));
                return (
                  <circle
                    key={peer.key}
                    className="relay-cluster-ring"
                    cx={x}
                    cy={y}
                    r={PEER_R + 7 + k * 6}
                    fill="none"
                    stroke={color}
                    strokeWidth={2.5}
                    strokeOpacity={cluster.group.enable ? 0.8 : 0.35}
                    strokeDasharray={member ? undefined : '3 3'}
                  />
                );
              })}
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
            const textW = text.length * 8.2;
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
                        cx={-pillW / 2 + 8 + textW + 5 + k * 9}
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
          const lx = side === 'start' ? x + PEER_R + 16 : side === 'end' ? x - PEER_R - 16 : x;
          // Above a node the label clears its group rings; the sub-line sits 14 px under it.
          const ly = side === 'middle' ? (y < cy ? y - PEER_R - 34 : y + PEER_R + 22) : y - 2;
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
              onClick={() => onSelectPeer(peer.key)}
              onKeyDown={onActivate(() => onSelectPeer(peer.key))}
            >
              <title>{`${peer.tunnels.length} ${short(title, compact ? 16 : 26)} ${short(subtitle, compact ? 18 : 30)} · ${healthName(peer.health)}`}</title>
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
      {topology.clusters.length > 0 && (
        <div className="relay-legend relay-legend-groups">
          {topology.clusters.map((cluster, k) => (
            <span
              key={cluster.group.id}
              className="relay-legend-item relay-cluster-label"
              dir={dir}
            >
              <span
                className="relay-legend-ring"
                style={{ borderColor: groupColors[k % groupColors.length] }}
              />
              {`${cluster.group.name} · ${t(`pages.relay.topology.mode.${cluster.group.mode === 'failover' ? 'failover' : 'balance'}`)} · ${t('pages.relay.topology.carrying', { live: cluster.active.length, total: cluster.group.members.length })}`}
            </span>
          ))}
        </div>
      )}
      <div className="relay-legend">
        {(['up', 'degraded', 'down', 'connecting', 'disabled'] as Health[]).map((h) => (
          <span key={h} className="relay-legend-item" dir={dir}>
            <span className="relay-legend-dot" style={{ background: palette[h] }} />
            {healthName(h)}
          </span>
        ))}
        <span className="relay-legend-item relay-legend-note" dir={dir}>
          {t('pages.relay.topology.widthHint')}
        </span>
      </div>
    </div>
  );
}
