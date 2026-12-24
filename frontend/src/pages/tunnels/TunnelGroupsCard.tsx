import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Alert,
  Button,
  Card,
  Col,
  Flex,
  Form,
  Input,
  InputNumber,
  Modal,
  Popconfirm,
  Row,
  Segmented,
  Select,
  Space,
  Switch,
  Table,
  Tag,
  Typography,
} from 'antd';
import {
  ArrowDownOutlined,
  ArrowUpOutlined,
  DeleteOutlined,
  EditOutlined,
  PlusOutlined,
} from '@ant-design/icons';

import { keys } from '@/api/queryKeys';
import { useGroupsLiveQuery } from '@/api/queries/useTunnelsQuery';
import { selectTagRender } from '@/components/form';
import type { TunnelGroupLive, TunnelGroupView, TunnelRelay, TunnelView } from '@/generated/types';
import { HttpUtil } from '@/utils';
import GroupLive from './GroupLive';
import PortListField from './PortListField';
import { L2TP_FORWARDS, activeMembers, groupCandidates, moveMember } from './groupMembers';
import {
  addPorts,
  formatPortList,
  forwardText,
  noteKey,
  notesOf,
  parsePortList,
  withNotes,
} from './portList';

type Mode = 'failover' | 'balance' | 'weighted';

interface GroupForm {
  id: number;
  name: string;
  mode: Mode;
  members: number[];
  // weights are the members' in their order; measured ones are used while automatic is on.
  weights: number[];
  automatic: boolean;
  backups: number[];
  draining: number[];
  sticky: boolean;
  ports: string;
  notes: Record<string, string>;
  enable: boolean;
  relayId: number;
}

const EMPTY: GroupForm = {
  id: 0,
  relayId: 0,
  name: '',
  mode: 'failover',
  members: [],
  weights: [],
  automatic: true,
  backups: [],
  draining: [],
  sticky: false,
  ports: '',
  notes: {},
  enable: true,
};

// A group's ports are rules of the server that runs it, as a kernel link's are.
const GROUP_KIND = 'gre';

const EVEN_WEIGHT = 50;

const JSON_BODY = { headers: { 'Content-Type': 'application/json' } };

function formOf(g: TunnelGroupView): GroupForm {
  const weights = g.weights ?? [];
  return {
    id: g.id,
    name: g.name,
    mode: g.mode === 'balance' || g.mode === 'weighted' ? g.mode : 'failover',
    members: g.members,
    weights: g.members.map((_, i) => weights[i] ?? EVEN_WEIGHT),
    automatic: weights.length === 0,
    backups: g.backups ?? [],
    draining: g.draining ?? [],
    sticky: g.sticky ?? false,
    ports: formatPortList(g.forwards),
    notes: notesOf(g.forwards),
    enable: g.enable,
    relayId: g.relayId ?? 0,
  };
}

interface LiveOf {
  data?: TunnelGroupLive[];
  isError: boolean;
}

// RelayLive hands the groups running on one relay to whoever shows them; each relay is a query.
function RelayLive({
  relayId,
  children,
}: {
  relayId: number;
  children: (live: LiveOf) => React.ReactNode;
}) {
  return children(useGroupsLiveQuery(relayId, true));
}

export default function TunnelGroupsCard({
  tunnels,
  relays = [],
}: {
  tunnels: TunnelView[];
  relays?: TunnelRelay[];
}) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const [form, setForm] = useState<GroupForm | null>(null);
  const [saving, setSaving] = useState(false);
  const groups = useQuery({
    queryKey: keys.tunnels.groups(),
    queryFn: async () => {
      const msg = await HttpUtil.get<TunnelGroupView[]>('/panel/api/tunnels/groups', undefined, {
        silent: true,
      });
      return msg?.success && Array.isArray(msg.obj) ? msg.obj : [];
    },
  });
  // Where a group can run: this server, and each managed relay with two tunnels from here.
  const places = [
    { relayId: 0, name: t('pages.tunnels.groups.thisServer') },
    ...relays.map((r) => ({ relayId: r.id, name: r.name })),
  ].filter((p) => groupCandidates(tunnels, p.relayId).length >= 2);
  const candidates = groupCandidates(tunnels, form?.relayId ?? 0);
  const nameOf = (id: number) => tunnels.find((x) => x.id === id)?.name ?? `#${id}`;
  const parsed = parsePortList(form?.ports ?? '', GROUP_KIND);
  const hostNamed = 'forwards' in parsed && parsed.forwards.some((f) => f.host);
  const savable = !!form && 'forwards' in parsed && parsed.forwards.length > 0 && !hostNamed;
  if (places.length === 0 && (groups.data?.length ?? 0) === 0) return null;
  const placeName = (relayId: number) =>
    relayId > 0
      ? (relays.find((r) => r.id === relayId)?.name ?? `#${relayId}`)
      : t('pages.tunnels.groups.thisServer');
  const refresh = () => queryClient.invalidateQueries({ queryKey: keys.tunnels.groups() });

  async function save() {
    if (!form || !('forwards' in parsed)) return;
    setSaving(true);
    try {
      const msg = await HttpUtil.post<TunnelGroupView>(
        '/panel/api/tunnels/groups/save',
        {
          id: form.id,
          name: form.name,
          mode: form.mode,
          members: form.members,
          backups: form.backups,
          sticky: form.sticky,
          weights: form.mode === 'weighted' && !form.automatic ? form.weights : [],
          draining: form.draining,
          forwards: withNotes(parsed.forwards, form.notes),
          enable: form.enable,
          relayId: form.relayId,
        },
        JSON_BODY,
      );
      if (msg?.success) {
        setForm(null);
        await refresh();
      }
    } finally {
      setSaving(false);
    }
  }

  async function drain(group: TunnelGroupView, tunnelId: number, on: boolean, cut: boolean) {
    await HttpUtil.post(
      `/panel/api/tunnels/groups/drain/${group.id}`,
      { tunnelId, drain: on, cut },
      JSON_BODY,
    );
    await refresh();
  }

  const setMembers = (members: number[]) =>
    form &&
    setForm({
      ...form,
      members,
      weights: members.map((id) => form.weights[form.members.indexOf(id)] ?? EVEN_WEIGHT),
      backups: form.backups.filter((id) => !members.includes(id)),
      draining: form.draining.filter((id) => members.includes(id) || form.backups.includes(id)),
    });

  const total = form ? form.weights.reduce((n, w) => n + w, 0) : 0;

  const showLive = (g: TunnelGroupView) => (
    <RelayLive relayId={g.relayId ?? 0}>
      {(live) => {
        const now = live.data?.find((l) => (g.relayId ? l.pairId === g.pairId : l.id === g.id));
        if (!g.enable) {
          return (
            <Typography.Text type="secondary">{t('pages.tunnels.groups.off')}</Typography.Text>
          );
        }
        if (!now) {
          return (
            <Typography.Text type="secondary">
              {live.isError && g.relayId
                ? t('pages.tunnels.groups.liveOldRelay')
                : t('pages.tunnels.groups.liveWaiting')}
            </Typography.Text>
          );
        }
        // A relay names its tunnels by ids of its own; the pair id is the same on both sides.
        const here = (m: { tunnelId: number; pairId: string }) =>
          g.relayId ? tunnels.find((x) => x.pairId === m.pairId) : undefined;
        return (
          <GroupLive
            group={g}
            live={now}
            nameOf={(m) => here(m)?.name ?? (m.name || nameOf(m.tunnelId))}
            onDrain={(pairId, tunnelId, on, cut) =>
              void drain(g, here({ tunnelId, pairId })?.id ?? tunnelId, on, cut)
            }
          />
        );
      }}
    </RelayLive>
  );

  return (
    <Card
      size="small"
      style={{ marginTop: 16 }}
      title={t('pages.tunnels.groups.title')}
      extra={
        <Button
          icon={<PlusOutlined aria-hidden />}
          disabled={places.length === 0}
          onClick={() => setForm({ ...EMPTY, relayId: places[0]?.relayId ?? 0 })}
        >
          {t('pages.tunnels.groups.add')}
        </Button>
      }
    >
      <Typography.Paragraph type="secondary">
        {t('pages.tunnels.groups.intro')}
      </Typography.Paragraph>
      <Table<TunnelGroupView>
        rowKey="id"
        size="small"
        pagination={false}
        dataSource={groups.data ?? []}
        locale={{ emptyText: t('pages.tunnels.groups.empty') }}
        scroll={{ x: 'max-content' }}
        expandable={{ expandedRowRender: showLive }}
        columns={[
          {
            title: t('pages.tunnels.groups.name'),
            key: 'name',
            render: (_v, g) => (
              <Space size={4}>
                <span>{g.name}</span>
                {!g.enable && <Tag>{t('disabled')}</Tag>}
                {g.pairId && !g.relayId && <Tag>{t('pages.tunnels.groups.placed')}</Tag>}
              </Space>
            ),
          },
          {
            title: t('pages.tunnels.groups.runsOn'),
            key: 'runsOn',
            render: (_v, g) => placeName(g.relayId ?? 0),
          },
          {
            title: t('pages.tunnels.groups.mode'),
            key: 'mode',
            render: (_v, g) => <Tag color="blue">{t(`pages.tunnels.groups.${g.mode}`)}</Tag>,
          },
          {
            title: t('pages.tunnels.groups.members'),
            key: 'members',
            render: (_v, g) => {
              const backups = g.backups ?? [];
              const draining = g.draining ?? [];
              const weights = g.weights ?? [];
              const active = activeMembers(g.mode, g.members, backups, tunnels, draining);
              const tag = (id: number, detail: string) => (
                <Tag key={id} color={active.includes(id) ? 'green' : undefined}>
                  {nameOf(id)}
                  {detail && ` · ${detail}`}
                  {draining.includes(id) && ` · ${t('pages.tunnels.groups.reason.draining')}`}
                </Tag>
              );
              return (
                <Space size={[4, 4]} wrap>
                  {g.members.map((id, i) =>
                    tag(id, g.mode === 'weighted' && weights[i] ? `${weights[i]}` : ''),
                  )}
                  {backups.map((id) => tag(id, t('pages.tunnels.groups.backup')))}
                  {g.sticky && <Tag color="purple">{t('pages.tunnels.groups.stickyTag')}</Tag>}
                </Space>
              );
            },
          },
          {
            title: t('pages.tunnels.portsTitle'),
            key: 'forwards',
            render: (_v, g) => (
              <Space size={[8, 0]} wrap>
                {g.forwards
                  .filter((f) => !f.off)
                  .map((f) => (
                    <bdi dir="ltr" key={noteKey(f)}>
                      {forwardText(f)}
                    </bdi>
                  ))}
              </Space>
            ),
          },
          {
            key: 'actions',
            render: (_v, g) => (
              <Space>
                <Button
                  type="text"
                  icon={<EditOutlined aria-hidden />}
                  aria-label={t('edit')}
                  onClick={() => setForm(formOf(g))}
                />
                <Popconfirm
                  title={t('pages.tunnels.groups.confirmDelete')}
                  onConfirm={async () => {
                    const msg = await HttpUtil.post(`/panel/api/tunnels/groups/del/${g.id}`);
                    if (msg?.success) await refresh();
                  }}
                >
                  <Button
                    type="text"
                    danger
                    icon={<DeleteOutlined aria-hidden />}
                    aria-label={t('delete')}
                  />
                </Popconfirm>
              </Space>
            ),
          },
        ]}
      />
      <Modal
        open={!!form}
        title={form?.id ? t('pages.tunnels.groups.edit') : t('pages.tunnels.groups.add')}
        okText={t('save')}
        okButtonProps={{ disabled: !savable }}
        confirmLoading={saving}
        onOk={() => void save()}
        onCancel={() => setForm(null)}
        width={680}
        destroyOnHidden
      >
        {form && (
          <Form layout="vertical" component="div">
            <Row gutter={12}>
              <Col xs={24} md={16}>
                <Form.Item label={t('pages.tunnels.groups.name')} htmlFor="tg-name">
                  <Input
                    id="tg-name"
                    value={form.name}
                    onChange={(e) => setForm({ ...form, name: e.target.value })}
                  />
                </Form.Item>
              </Col>
              <Col xs={24} md={8}>
                <Form.Item label={t('enable')} htmlFor="tg-enable">
                  <Switch
                    id="tg-enable"
                    checked={form.enable}
                    onChange={(v) => setForm({ ...form, enable: v })}
                  />
                </Form.Item>
              </Col>
            </Row>
            {places.length > 1 || form.relayId > 0 ? (
              <Form.Item
                label={t('pages.tunnels.groups.runsOn')}
                htmlFor="tg-runs-on"
                tooltip={t('pages.tunnels.groups.runsOnHint')}
              >
                <Select
                  id="tg-runs-on"
                  value={form.relayId}
                  disabled={form.id > 0}
                  onChange={(relayId) =>
                    setForm({ ...form, relayId, members: [], weights: [], backups: [] })
                  }
                  options={places.map((p) => ({ value: p.relayId, label: p.name }))}
                />
              </Form.Item>
            ) : null}
            <Form.Item label={t('pages.tunnels.groups.mode')} htmlFor="tg-mode">
              <Segmented
                id="tg-mode"
                value={form.mode}
                onChange={(v) => setForm({ ...form, mode: v as Mode })}
                options={(['failover', 'balance', 'weighted'] as const).map((mode) => ({
                  value: mode,
                  label: t(`pages.tunnels.groups.${mode}`),
                }))}
              />
            </Form.Item>
            <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginTop: -12 }}>
              {t(`pages.tunnels.groups.${form.mode}Hint`)}
            </Typography.Paragraph>
            <Form.Item
              label={t('pages.tunnels.groups.members')}
              htmlFor="tg-members"
              tooltip={t('pages.tunnels.groups.membersHint')}
            >
              <Select
                id="tg-members"
                mode="multiple"
                tagRender={selectTagRender}
                value={form.members}
                onChange={setMembers}
                options={candidates.map((c) => ({
                  value: c.id,
                  label: `${c.name} · ${c.settings.remoteAddr || c.kind}`,
                }))}
              />
            </Form.Item>
            {form.mode === 'weighted' && (
              <Form.Item
                label={t('pages.tunnels.groups.automatic')}
                htmlFor="tg-automatic"
                extra={t('pages.tunnels.groups.automaticHint')}
              >
                <Switch
                  id="tg-automatic"
                  checked={form.automatic}
                  onChange={(automatic) => setForm({ ...form, automatic })}
                />
              </Form.Item>
            )}
            {form.members.length > 1 &&
              (form.mode === 'failover' || (form.mode === 'weighted' && !form.automatic)) && (
                <Flex vertical gap={6} role="list" style={{ marginBottom: 16 }}>
                  {form.members.map((id, i) => (
                    <Flex key={id} role="listitem" align="center" gap={8}>
                      {form.mode === 'failover' ? (
                        <>
                          <Tag style={{ marginInlineEnd: 0 }}>{i + 1}</Tag>
                          <Typography.Text style={{ flex: 1 }}>{nameOf(id)}</Typography.Text>
                          {([-1, 1] as const).map((by) => (
                            <Button
                              key={by}
                              size="small"
                              type="text"
                              disabled={i + by < 0 || i + by >= form.members.length}
                              aria-label={t(
                                by < 0
                                  ? 'pages.tunnels.groups.earlier'
                                  : 'pages.tunnels.groups.later',
                                { name: nameOf(id) },
                              )}
                              icon={
                                by < 0 ? (
                                  <ArrowUpOutlined aria-hidden />
                                ) : (
                                  <ArrowDownOutlined aria-hidden />
                                )
                              }
                              onClick={() =>
                                setForm({
                                  ...form,
                                  members: moveMember(form.members, i, by),
                                  weights: moveMember(form.weights, i, by),
                                })
                              }
                            />
                          ))}
                        </>
                      ) : (
                        <>
                          <Typography.Text style={{ flex: 1 }}>{nameOf(id)}</Typography.Text>
                          <InputNumber
                            min={1}
                            max={100}
                            size="small"
                            value={form.weights[i]}
                            aria-label={t('pages.tunnels.groups.weightOf', { name: nameOf(id) })}
                            onChange={(w) =>
                              setForm({
                                ...form,
                                weights: form.weights.map((x, j) => (j === i ? (w ?? 1) : x)),
                              })
                            }
                          />
                          <Typography.Text type="secondary" style={{ width: 48 }}>
                            <bdi dir="ltr">
                              {total > 0 ? Math.round((100 * form.weights[i]) / total) : 0}%
                            </bdi>
                          </Typography.Text>
                        </>
                      )}
                    </Flex>
                  ))}
                </Flex>
              )}
            <Form.Item
              label={t('pages.tunnels.groups.backups')}
              htmlFor="tg-backups"
              tooltip={t('pages.tunnels.groups.backupsHint')}
            >
              <Select
                id="tg-backups"
                mode="multiple"
                tagRender={selectTagRender}
                value={form.backups}
                onChange={(backups) => setForm({ ...form, backups })}
                options={candidates
                  .filter((c) => !form.members.includes(c.id))
                  .map((c) => ({
                    value: c.id,
                    label: `${c.name} · ${c.settings.remoteAddr || c.kind}`,
                  }))}
              />
            </Form.Item>
            {form.mode !== 'failover' && (
              <Form.Item
                label={t('pages.tunnels.groups.sticky')}
                htmlFor="tg-sticky"
                tooltip={t('pages.tunnels.groups.stickyHint')}
              >
                <Switch
                  id="tg-sticky"
                  checked={form.sticky}
                  onChange={(sticky) => setForm({ ...form, sticky })}
                />
              </Form.Item>
            )}
            <PortListField
              label={t('pages.tunnels.forwardListen')}
              hint={t('pages.tunnels.groups.portsHint')}
              text={form.ports}
              onChange={(ports) => setForm({ ...form, ports })}
              parsed={parsed}
              kind={GROUP_KIND}
              transport=""
              notes={form.notes}
              onNotes={(notes) => setForm({ ...form, notes })}
              placeholder="443, 2053-2096/both, 51820/udp, 8443:443"
            />
            {hostNamed && (
              <Alert
                type="error"
                showIcon
                style={{ marginBottom: 12 }}
                title={t('pages.tunnels.groups.noHost')}
              />
            )}
            <Button
              onClick={() =>
                setForm({
                  ...form,
                  sticky: form.mode === 'failover' ? form.sticky : true,
                  ports: addPorts(form.ports, L2TP_FORWARDS, GROUP_KIND),
                })
              }
            >
              {t('pages.tunnels.l2tpPreset')}
            </Button>
            <Typography.Paragraph type="secondary" style={{ marginTop: 8 }}>
              {t('pages.tunnels.l2tpPresetHint')}
            </Typography.Paragraph>
          </Form>
        )}
      </Modal>
    </Card>
  );
}
