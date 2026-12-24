import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useQueryClient } from '@tanstack/react-query';
import {
  Alert,
  Button,
  Modal,
  Popconfirm,
  Segmented,
  Space,
  Switch,
  Table,
  Tag,
  Tooltip,
  Typography,
} from 'antd';
import { DeleteOutlined, ThunderboltOutlined } from '@ant-design/icons';

import { keys } from '@/api/queryKeys';
import { useTunnelPortsQuery } from '@/api/queries/useTunnelsQuery';
import { useMediaQuery } from '@/hooks/useMediaQuery';
import type {
  PortCheck,
  PortForward,
  TunnelCheck,
  TunnelInboundPorts,
  TunnelPort,
  TunnelRequest,
  TunnelView,
} from '@/generated/types';
import { HttpUtil, SizeFormatter } from '@/utils';
import { isTunnelEdition } from '@/utils/edition';
import PortCheckNotice from './PortCheckNotice';
import PortListField from './PortListField';
import {
  formatPortList,
  forwardText,
  freePort,
  noteKey,
  parsePortList,
  withNotes,
} from './portList';

interface TunnelPortsModalProps {
  tunnel: TunnelView;
  onClose: () => void;
  onSaved: () => void;
}

type Side = 'server' | 'client';

const JSON_BODY = { headers: { 'Content-Type': 'application/json' } };

const CHECK_COLORS: Record<string, string> = {
  open: 'success',
  refused: 'error',
  silent: 'error',
  unknown: 'default',
};

function forwardsOf(tunnel: TunnelView, side: Side): PortForward[] {
  return (side === 'server' ? tunnel.settings.forwards : tunnel.settings.reverseForwards) ?? [];
}

function requestOf(tunnel: TunnelView, side: Side, forwards: PortForward[]): TunnelRequest {
  return {
    name: tunnel.name,
    kind: tunnel.kind,
    role: tunnel.role,
    enable: tunnel.enable,
    relayId: tunnel.relayId,
    settings: {
      ...tunnel.settings,
      [side === 'server' ? 'forwards' : 'reverseForwards']: forwards,
    },
  };
}

// The far end's program is the plainest answer; what the listening end met comes next.
function CheckTags({ row }: { row: TunnelPort }) {
  const { t } = useTranslation();
  const tags = (checks: PortCheck[] | undefined, from: 'served' | 'through') =>
    (checks ?? []).map((c) => (
      <Tooltip key={`${from}-${c.proto}`} title={t(`pages.tunnels.portCheck.${from}`)}>
        <Tag color={CHECK_COLORS[c.state]} style={{ marginInlineEnd: 0 }}>
          {c.proto.toUpperCase()}{' '}
          {from === 'served' && c.state === 'refused'
            ? t('pages.tunnels.portCheck.nobody')
            : t(`pages.tunnels.portCheck.${c.state}`)}
          {c.program ? ` · ${c.program}` : ''}
        </Tag>
      </Tooltip>
    ));
  return (
    <Space size={4} wrap>
      {tags(row.through, 'through')}
      {tags(row.served, 'served')}
    </Space>
  );
}

// TunnelPortsModal is a tunnel's ports on their own: what each carries, whether it answers, and
// adding, switching off or removing one without opening the whole tunnel form.
export default function TunnelPortsModal({ tunnel, onClose, onSaved }: TunnelPortsModalProps) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const { isMobile } = useMediaQuery();
  const [side, setSide] = useState<Side>('server');
  const [text, setText] = useState('');
  const [notes, setNotes] = useState<Record<string, string>>({});
  const [check, setCheck] = useState<TunnelCheck | null>(null);
  const [checked, setChecked] = useState<TunnelPort[] | null>(null);
  const [testing, setTesting] = useState(false);
  const [saving, setSaving] = useState(false);
  const [inbounds, setInbounds] = useState<TunnelInboundPorts[]>([]);
  const live = useTunnelPortsQuery(tunnel.id);

  const stored = useMemo(() => forwardsOf(tunnel, side), [tunnel, side]);
  const settings = tunnel.settings;
  const transport = tunnel.kind === 'reverse' ? (settings.transport ?? '') : '';
  const more = useMemo(
    () => ({ engine: settings.engine, carrier: settings.carrier, peerIp: settings.peerIp }),
    [settings.engine, settings.carrier, settings.peerIp],
  );
  // The new ports are read together with the ones there, so a port listed twice shows here.
  const together = [formatPortList(stored), text].filter((s) => s.trim() !== '').join(', ');
  const added = parsePortList(text, tunnel.kind, transport, more);
  const whole = parsePortList(together, tunnel.kind, transport, more);
  const parsed = 'error' in added ? added : 'error' in whole ? whole : added;
  const ready = text.trim() !== '' && 'forwards' in parsed;

  useEffect(() => {
    if (isTunnelEdition()) return;
    void HttpUtil.get<TunnelInboundPorts[]>('/panel/api/tunnels/inboundPorts', undefined, {
      silent: true,
    }).then((msg) => setInbounds(msg.success && Array.isArray(msg.obj) ? msg.obj : []));
  }, []);

  const seq = useRef(0);
  useEffect(() => {
    const mine = ++seq.current;
    if (!ready) return;
    const timer = setTimeout(() => {
      const other = formatPortList(forwardsOf(tunnel, side === 'server' ? 'client' : 'server'));
      void HttpUtil.post<TunnelCheck>(
        '/panel/api/tunnels/check',
        {
          id: tunnel.id,
          tunnel: requestOf(tunnel, side, stored),
          forwardsText: side === 'server' ? together : other,
          reverseForwardsText: side === 'server' ? other : together,
        },
        { ...JSON_BODY, silent: true },
      ).then((msg) => {
        if (mine === seq.current) setCheck(msg.success && msg.obj ? msg.obj : null);
      });
    }, 500);
    return () => clearTimeout(timer);
  }, [ready, together, tunnel, side, stored]);

  async function save(forwards: PortForward[]) {
    setSaving(true);
    try {
      const msg = await HttpUtil.post(
        `/panel/api/tunnels/update/${tunnel.id}`,
        requestOf(tunnel, side, forwards),
        JSON_BODY,
      );
      if (!msg.success) return false;
      setChecked(null);
      onSaved();
      void queryClient.invalidateQueries({ queryKey: keys.tunnels.ports(tunnel.id) });
      return true;
    } finally {
      setSaving(false);
    }
  }

  async function add() {
    if (!('forwards' in added)) return;
    if (await save([...stored, ...withNotes(added.forwards, notes)])) {
      setText('');
      setNotes({});
      setCheck(null);
    }
  }

  async function test() {
    setTesting(true);
    try {
      const msg = await HttpUtil.post<TunnelPort[]>(
        `/panel/api/tunnels/ports/${tunnel.id}/check`,
        undefined,
        { silentSuccess: true },
      );
      if (msg.success && Array.isArray(msg.obj)) setChecked(msg.obj);
    } finally {
      setTesting(false);
    }
  }

  const change = (at: number, patch: Partial<PortForward> | null) =>
    void save(
      patch
        ? stored.map((f, i) => (i === at ? { ...f, ...patch } : f))
        : stored.filter((_, i) => i !== at),
    );
  const same = (row: TunnelPort, f: PortForward) =>
    row.side === side && noteKey(row) === noteKey(f) && !!row.off === !!f.off;
  const rows = stored.map((f, at) => ({
    at,
    forward: f,
    now: live.data?.find((r) => same(r, f)),
    tested: checked?.find((r) => same(r, f)),
  }));
  type Row = (typeof rows)[number];
  const backpack = tunnel.kind === 'reverse' || tunnel.kind === 'l3';
  const counted = rows.some((r) => r.now?.known);

  return (
    <Modal
      open
      width={820}
      title={t('pages.tunnels.portsOf', { name: tunnel.name })}
      onCancel={onClose}
      footer={<Button onClick={onClose}>{t('close')}</Button>}
    >
      <Segmented
        block
        vertical={isMobile}
        style={{ marginBottom: 12 }}
        value={side}
        onChange={(v) => {
          setSide(v as Side);
          setText('');
          setNotes({});
          setCheck(null);
        }}
        options={[
          { value: 'server', label: t('pages.tunnels.forwards') },
          { value: 'client', label: t('pages.tunnels.reverseForwards') },
        ]}
      />
      <Table<Row>
        rowKey="at"
        size="small"
        pagination={false}
        loading={saving}
        scroll={{ x: 'max-content', y: 320 }}
        dataSource={rows}
        locale={{ emptyText: t('pages.tunnels.noPorts') }}
        columns={[
          {
            title: t('enable'),
            key: 'on',
            render: (_v, r) => (
              <Switch
                size="small"
                checked={!r.forward.off}
                aria-label={t('pages.tunnels.portOn', { port: forwardText(r.forward) })}
                onChange={(on) => change(r.at, { off: !on })}
              />
            ),
          },
          {
            title: t('pages.tunnels.portsTitle'),
            key: 'port',
            render: (_v, r) => (
              <Space direction="vertical" size={0}>
                <Typography.Text
                  delete={r.forward.off}
                  type={r.forward.off ? 'secondary' : undefined}
                >
                  <bdi dir="ltr">{forwardText(r.forward)}</bdi>
                </Typography.Text>
                {r.forward.note && (
                  <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                    {r.forward.note}
                  </Typography.Text>
                )}
              </Space>
            ),
          },
          {
            title: t('pages.tunnels.traffic'),
            key: 'traffic',
            render: (_v, r) =>
              r.now?.use?.counted ? (
                <bdi dir="ltr">{`↑ ${SizeFormatter.sizeFormat(r.now.use.upBytes)} · ↓ ${SizeFormatter.sizeFormat(r.now.use.downBytes)}`}</bdi>
              ) : (
                '-'
              ),
          },
          {
            title: t('pages.tunnels.connections'),
            key: 'connections',
            render: (_v, r) => (r.now?.use ? r.now.use.connections : '-'),
          },
          {
            title: t('pages.tunnels.portCheck.title'),
            key: 'check',
            render: (_v, r) => (r.tested ? <CheckTags row={r.tested} /> : '-'),
          },
          {
            key: 'remove',
            render: (_v, r) => (
              <Popconfirm
                title={t('pages.tunnels.removePort', { port: forwardText(r.forward) })}
                onConfirm={() => change(r.at, null)}
              >
                <Button
                  type="text"
                  danger
                  size="small"
                  aria-label={t('remove')}
                  icon={<DeleteOutlined aria-hidden />}
                />
              </Popconfirm>
            ),
          },
        ]}
      />
      <Space wrap style={{ marginBlock: 12 }}>
        <Button
          icon={<ThunderboltOutlined aria-hidden />}
          loading={testing}
          disabled={!tunnel.enable || stored.length === 0}
          onClick={() => void test()}
        >
          {t('pages.tunnels.portCheck.run')}
        </Button>
        <Typography.Text type="secondary">{t('pages.tunnels.portCheck.hint')}</Typography.Text>
      </Space>
      {live.data && stored.some((f) => !f.off) && !counted && (
        <Typography.Paragraph type="secondary">
          {t('pages.tunnels.countedThere')}
        </Typography.Paragraph>
      )}
      {backpack && (
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 12 }}
          title={t('pages.tunnels.backpackRestart')}
        />
      )}
      <PortListField
        label={t('pages.tunnels.addForward')}
        hint={
          side === 'server'
            ? t('pages.tunnels.forwardsHint')
            : t('pages.tunnels.reverseForwardsHint')
        }
        text={text}
        onChange={(v) => {
          setText(v);
          setCheck(null);
        }}
        parsed={parsed}
        kind={tunnel.kind}
        transport={transport}
        engine={settings.engine}
        inbounds={side === 'server' ? inbounds : undefined}
        notes={notes}
        onNotes={setNotes}
        placeholder="443, 2053-2096/both, 51820/udp"
      />
      {ready && (
        <PortCheckNotice
          check={check}
          canUse={(taken, free) => freePort(text, taken, free) !== null}
          onUse={(taken, free) => setText(freePort(text, taken, free) ?? text)}
        />
      )}
      <Button
        type="primary"
        disabled={!ready || !!check?.error}
        loading={saving}
        onClick={() => void add()}
      >
        {t('pages.tunnels.addForward')}
      </Button>
    </Modal>
  );
}
