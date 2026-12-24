import { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Alert,
  Badge,
  Button,
  Descriptions,
  Form,
  Input,
  Modal,
  Radio,
  Select,
  Space,
  Spin,
  Tag,
  Typography,
} from 'antd';
import { CopyOutlined } from '@ant-design/icons';

import { keys } from '@/api/queryKeys';
import type {
  BenchResult,
  TunnelBenchCreated,
  TunnelBenchEnds,
  TunnelBenchGrant,
  TunnelBenchReport,
  TunnelInboundPorts,
  TunnelRelay,
  TunnelRequest,
  TunnelStatus,
} from '@/generated/types';
import { useDatepicker } from '@/hooks/useDatepicker';
import { ClipboardManager, HttpUtil, IntlUtil } from '@/utils';
import { getMessage } from '@/utils/messageBus';
import { isTunnelEdition } from '@/utils/edition';
import PortListField from './PortListField';
import {
  benchName,
  isolate,
  relayOfPeer,
  resultToRequest,
  suggestedName,
  tuningLabels,
} from './benchInfo';
import { addPorts, parsePortList } from './portList';
import { STATE_COLORS, isKernel } from './tunnelInfo';

type OtherEnd = 'relay' | 'link' | 'code';

interface BenchCreateModalProps {
  report: TunnelBenchReport;
  result: BenchResult;
  relays: TunnelRelay[];
  grant?: TunnelBenchGrant | null;
  onClose: () => void;
  // onOpenForm hands the same tunnel to the tunnel form, where every setting can be changed.
  onOpenForm: (draft: TunnelRequest) => void;
}

export default function BenchCreateModal({
  report,
  result,
  relays,
  grant,
  onClose,
  onOpenForm,
}: BenchCreateModalProps) {
  const { t } = useTranslation();
  const { datepicker } = useDatepicker();
  const queryClient = useQueryClient();
  const matched = relayOfPeer(relays, report);
  const byRelay = report.role === 'client' && relays.length > 0;
  const byLink = !!grant && !grant.given && grant.id === report.id;
  const [name, setName] = useState(() => suggestedName(result, report.peer));
  const [portsText, setPortsText] = useState('');
  const [other, setOther] = useState<OtherEnd>(matched ? 'relay' : byLink ? 'link' : 'code');
  const [relayId, setRelayId] = useState(matched?.id ?? relays[0]?.id ?? 0);
  const [inbounds, setInbounds] = useState<TunnelInboundPorts[]>([]);
  const [saving, setSaving] = useState(false);
  const [made, setMade] = useState<TunnelBenchCreated | null>(null);
  const transport = result.kind === 'reverse' ? (result.transport ?? '') : '';
  const more = useMemo(
    () => ({ engine: result.engine, carrier: result.carrier }),
    [result.engine, result.carrier],
  );
  const parsed = useMemo(
    () => parsePortList(portsText, result.kind, transport, more),
    [portsText, result.kind, transport, more],
  );

  // The accounts' panel knows what it serves: its inbounds' ports are what a relay forwards.
  useEffect(() => {
    if (isTunnelEdition() || report.role !== 'client') return;
    void HttpUtil.get<TunnelInboundPorts[]>('/panel/api/tunnels/inboundPorts', undefined, {
      silent: true,
    }).then((msg) => {
      const list = msg.success && Array.isArray(msg.obj) ? msg.obj : [];
      setInbounds(list);
      setPortsText((text) =>
        text === ''
          ? addPorts(
              '',
              list.flatMap((ib) => ib.forwards),
              result.kind,
              transport,
              more,
            )
          : text,
      );
    });
  }, [report.role, result.kind, transport, more]);

  async function create() {
    setSaving(true);
    try {
      const msg = await HttpUtil.post<TunnelBenchCreated>(
        '/panel/api/tunnels/bench/create',
        {
          id: report.id,
          key: result.key,
          name: name.trim(),
          forwardsText: portsText,
          other,
          relayId: other === 'relay' ? relayId : 0,
        },
        { headers: { 'Content-Type': 'application/json' }, silentSuccess: true },
      );
      if (msg.success && msg.obj) {
        setMade(msg.obj);
        void queryClient.invalidateQueries({ queryKey: keys.tunnels.list() });
      }
    } finally {
      setSaving(false);
    }
  }

  const settings = [benchName(result), ...tuningLabels(result)];
  return (
    <Modal
      open
      width={680}
      title={t('pages.tunnels.bench.createTunnel')}
      okText={t('pages.tunnels.bench.createTunnel')}
      okButtonProps={{
        disabled: !name.trim() || 'error' in parsed,
        style: made ? { display: 'none' } : undefined,
      }}
      cancelText={made ? t('close') : t('cancel')}
      confirmLoading={saving}
      onOk={() => void create()}
      onCancel={onClose}
      destroyOnHidden
    >
      {made ? (
        <CreatedEnds made={made} report={report} result={result} />
      ) : (
        <>
          <Typography.Paragraph type="secondary">
            {t('pages.tunnels.bench.createHint')}
          </Typography.Paragraph>
          <Space size={4} wrap style={{ marginBottom: 16 }}>
            {settings.map((s) => (
              <Tag key={s} color="blue" dir="ltr">
                {s}
              </Tag>
            ))}
            {result.kind === 'l3' && (
              <Tag>
                {result.dialer === 'client'
                  ? t('pages.tunnels.bench.dialsClient')
                  : t('pages.tunnels.bench.dialsServer')}
              </Tag>
            )}
            <Button
              type="link"
              size="small"
              onClick={() => onOpenForm(resultToRequest(result, report, name.trim()))}
            >
              {t('pages.tunnels.bench.openForm')}
            </Button>
          </Space>
          {result.kind === 'sit' && (
            <Alert
              type="warning"
              showIcon
              title={t('pages.tunnels.bench.ipv6OnlyHint')}
              style={{ marginBottom: 16 }}
            />
          )}
          <Form layout="vertical">
            <Form.Item label={t('pages.tunnels.name')} htmlFor="bench-create-name">
              <Input
                id="bench-create-name"
                maxLength={64}
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
            </Form.Item>
            <PortListField
              label={t('pages.tunnels.forwardListen')}
              hint={t('pages.tunnels.forwardsHint')}
              text={portsText}
              onChange={setPortsText}
              parsed={parsed}
              kind={result.kind}
              transport={transport}
              more={more}
              inbounds={inbounds}
              placeholder="443, 2053-2096/both, 8443:443"
            />
            <Form.Item label={t('pages.tunnels.bench.otherEnd')}>
              <Radio.Group value={other} onChange={(e) => setOther(e.target.value as OtherEnd)}>
                <Space orientation="vertical">
                  {byRelay && <Radio value="relay">{t('pages.tunnels.bench.farEnd.relay')}</Radio>}
                  {byLink && (
                    <Radio value="link">
                      {t('pages.tunnels.bench.farEnd.link', {
                        time: isolate(IntlUtil.formatDate(grant?.until ?? 0, datepicker)),
                      })}
                    </Radio>
                  )}
                  <Radio value="code">{t('pages.tunnels.bench.farEnd.code')}</Radio>
                </Space>
              </Radio.Group>
            </Form.Item>
            {other === 'relay' && (
              <Form.Item label={t('pages.tunnels.relay')}>
                <Select
                  aria-label={t('pages.tunnels.relay')}
                  value={relayId}
                  onChange={setRelayId}
                  options={relays.map((r) => ({ label: r.name, value: r.id }))}
                />
              </Form.Item>
            )}
            {other === 'code' && !byLink && !matched && (
              <Typography.Text type="secondary">{t('pages.tunnels.bench.whyCode')}</Typography.Text>
            )}
          </Form>
        </>
      )}
    </Modal>
  );
}

const WAIT_MS = 30_000;

// CreatedEnds follows both ends of the new tunnel until they are up, and says what to check
// when they are not.
function CreatedEnds({
  made,
  report,
  result,
}: {
  made: TunnelBenchCreated;
  report: TunnelBenchReport;
  result: BenchResult;
}) {
  const { t } = useTranslation();
  const [since] = useState(() => Date.now());
  const ends = useQuery({
    queryKey: keys.tunnels.benchCreated(made.tunnel.id),
    queryFn: async () => {
      const msg = await HttpUtil.get<TunnelBenchEnds>(
        `/panel/api/tunnels/bench/created/${made.tunnel.id}`,
        undefined,
        { silent: true },
      );
      if (!msg.success || !msg.obj) throw new Error(msg.msg);
      return msg.obj;
    },
    refetchInterval: 2000,
    retry: false,
  });
  const state = ends.data;
  // A degraded end that gives a reason has its control channel up and carries nothing.
  const isUp = (s?: TunnelStatus | null) =>
    s?.state === 'up' || (s?.state === 'degraded' && !s.error);
  const bothUp = isUp(state?.local) && (!state?.remoteKnown || isUp(state?.remote));
  const late = !bothUp && ends.dataUpdatedAt - since > WAIT_MS;
  const sideName = (role: string) =>
    role === 'client'
      ? t('pages.tunnels.bench.sideNames.client')
      : t('pages.tunnels.bench.sideNames.server');
  const row = (label: string, status: TunnelStatus | null | undefined, error?: string) => ({
    key: label,
    label,
    children: status ? (
      <Space orientation="vertical" size={0}>
        <Badge
          color={STATE_COLORS[status.state]}
          text={
            t(`pages.tunnels.states.${status.state}`) +
            (isUp(status) && status.latencyMs > 0
              ? ` · ${isolate(`${status.latencyMs.toFixed(0)} ms`)}`
              : '')
          }
        />
        {status.error && (
          <Typography.Text type="secondary" dir="ltr">
            {status.error}
          </Typography.Text>
        )}
      </Space>
    ) : (
      (error ?? <Spin size="small" />)
    ),
  });
  return (
    <Space orientation="vertical" size={16} style={{ width: '100%' }}>
      <Alert
        type={bothUp ? 'success' : late ? 'warning' : 'info'}
        showIcon
        title={
          bothUp
            ? t(
                state?.remoteKnown
                  ? 'pages.tunnels.bench.created.bothUp'
                  : 'pages.tunnels.bench.created.localUp',
              )
            : made.other === 'code'
              ? t('pages.tunnels.bench.created.waitingCode')
              : late
                ? t('pages.tunnels.bench.created.notUp')
                : t('pages.tunnels.bench.created.waiting')
        }
        description={
          late && made.other !== 'code'
            ? isKernel(result.kind) || !state?.port
              ? t('pages.tunnels.bench.created.checkKernel')
              : t('pages.tunnels.bench.created.checkPort', {
                  port: isolate(state.port),
                  where: sideName(state.listener ?? 'server'),
                })
            : undefined
        }
      />
      <Descriptions
        size="small"
        column={1}
        items={[
          row(t('pages.tunnels.bench.created.here', { side: sideName(report.role) }), state?.local),
          ...(made.other === 'code' && !state?.remoteKnown
            ? []
            : [
                row(
                  t('pages.tunnels.bench.created.there', {
                    side: sideName(report.role === 'client' ? 'server' : 'client'),
                  }),
                  state?.remote,
                  state?.remoteError,
                ),
              ]),
        ]}
      />
      {made.code && (
        <Space orientation="vertical" style={{ width: '100%' }}>
          <Typography.Text>
            {report.role === 'client'
              ? t('pages.tunnels.pairingHintClient')
              : t('pages.tunnels.pairingHintServer')}
          </Typography.Text>
          <Input.TextArea
            aria-label={t('pages.tunnels.pairingCode')}
            readOnly
            dir="ltr"
            autoSize={{ minRows: 3, maxRows: 6 }}
            value={made.code}
            style={{ fontFamily: 'monospace' }}
          />
          <Button
            type="primary"
            icon={<CopyOutlined aria-hidden />}
            onClick={async () => {
              if (await ClipboardManager.copyText(made.code ?? ''))
                getMessage().success(t('copied'));
            }}
          >
            {t('copy')}
          </Button>
        </Space>
      )}
    </Space>
  );
}
