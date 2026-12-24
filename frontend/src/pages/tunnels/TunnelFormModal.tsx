import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Alert,
  Button,
  Col,
  Divider,
  Form,
  Input,
  InputNumber,
  Modal,
  Row,
  Segmented,
  Select,
  Space,
  Switch,
  Typography,
} from 'antd';
import { ReloadOutlined } from '@ant-design/icons';
import { FormProvider, useForm, useWatch } from 'react-hook-form';

import { FormField } from '@/components/form/rhf';
import type {
  TunnelCheck,
  TunnelInboundPorts,
  TunnelRelay,
  TunnelRequest,
  TunnelSuggestion,
  TunnelView,
} from '@/generated/types';
import { HttpUtil } from '@/utils';
import { isTunnelEdition } from '@/utils/edition';
import {
  DIRECT_TRANSPORTS,
  KERNEL_KINDS,
  L3_CARRIERS,
  REVERSE_TRANSPORTS,
  dialerOf,
  isKernel,
  kindLabel,
} from './tunnelInfo';
import {
  formatPortList,
  freePort,
  notesOf,
  parsePortList,
  portCount,
  returnPort,
  withNotes,
} from './portList';
import PortCheckNotice from './PortCheckNotice';
import PortListField from './PortListField';

interface TunnelFormModalProps {
  open: boolean;
  tunnel: TunnelView | null;
  // draft fills a new tunnel, as the tunnel test's recommendation does.
  draft?: TunnelRequest | null;
  relays: TunnelRelay[];
  onClose: (saved: boolean) => void;
}

// A new tunnel starts as BackPack layer 3: it gets through filtered paths, carries TCP and UDP,
// and can join a group, where a kernel link to a filtered relay often carries nothing.
function emptyRequest(): TunnelRequest {
  return {
    name: '',
    kind: 'l3',
    role: isTunnelEdition() ? 'server' : 'client',
    enable: true,
    relayId: 0,
    settings: {
      forwards: [],
      reverseForwards: [],
      nat: 'masquerade',
      transport: 'tcpmux',
      carrier: 'udp',
      dialer: 'server',
    },
  };
}

function fromView(t: TunnelView): TunnelRequest {
  return {
    name: t.name,
    kind: t.kind,
    role: t.role,
    enable: t.enable,
    relayId: t.relayId,
    settings: {
      ...t.settings,
      dialer: t.kind === 'reverse' || t.kind === 'l3' ? dialerOf(t.kind, t.settings.dialer) : '',
      forwards: t.settings.forwards ?? [],
      reverseForwards: t.settings.reverseForwards ?? [],
    },
  };
}

export default function TunnelFormModal({
  open,
  tunnel,
  draft,
  relays,
  onClose,
}: TunnelFormModalProps) {
  const { t } = useTranslation();
  const uid = useId();
  const methods = useForm<TunnelRequest>({ defaultValues: emptyRequest() });
  const { control, setValue, reset, handleSubmit } = methods;
  const kind = useWatch({ control, name: 'kind' });
  const role = useWatch({ control, name: 'role' });
  const dialer = useWatch({ control, name: 'settings.dialer' });
  const transport = useWatch({ control, name: 'settings.transport' });
  const port = useWatch({ control, name: 'settings.port' });
  const engine = useWatch({ control, name: 'settings.engine' });
  const carrier = useWatch({ control, name: 'settings.carrier' });
  const peerIp = useWatch({ control, name: 'settings.peerIp' });
  const values = useWatch({ control });
  const [saving, setSaving] = useState(false);
  const [forwardsText, setForwardsText] = useState('');
  const [reverseText, setReverseText] = useState('');
  const [notes, setNotes] = useState<Record<string, string>>({});
  const [reverseNotes, setReverseNotes] = useState<Record<string, string>>({});
  const [direction, setDirection] = useState<'forwards' | 'reverse'>('forwards');
  const [inbounds, setInbounds] = useState<TunnelInboundPorts[]>([]);
  const [check, setCheck] = useState<TunnelCheck | null>(null);
  const kernel = isKernel(kind);
  const backpack = kind === 'reverse' || kind === 'l3';
  const relayDials = backpack && dialerOf(kind, dialer) === 'server';
  const listTransport = kind === 'reverse' ? (transport ?? '') : '';
  const forwards = useMemo(
    () => parsePortList(forwardsText, kind, listTransport, { engine, carrier, peerIp }),
    [forwardsText, kind, listTransport, engine, carrier, peerIp],
  );
  const reverseForwards = useMemo(
    () => parsePortList(reverseText, kind, listTransport, { engine, carrier, peerIp }),
    [reverseText, kind, listTransport, engine, carrier, peerIp],
  );

  // The lists are loaded when the form opens on a tunnel, a draft or a blank one, during render
  // so the first paint shows them.
  const openedOn = open ? (tunnel ?? draft ?? 'new') : null;
  const [loadedFor, setLoadedFor] = useState<typeof openedOn>(null);
  if (openedOn !== loadedFor) {
    setLoadedFor(openedOn);
    if (openedOn !== null) {
      const start = tunnel
        ? fromView(tunnel).settings
        : (draft?.settings ?? emptyRequest().settings);
      setForwardsText(formatPortList(start.forwards ?? []));
      setReverseText(formatPortList(start.reverseForwards ?? []));
      setNotes(notesOf(start.forwards ?? []));
      setReverseNotes(notesOf(start.reverseForwards ?? []));
      setDirection('forwards');
      setCheck(null);
    }
  }

  const suggest = useCallback(
    async (fillToken: boolean) => {
      const msg = await HttpUtil.get<TunnelSuggestion>('/panel/api/tunnels/suggest', undefined, {
        silent: true,
      });
      if (!msg.success || !msg.obj) return;
      const s = msg.obj;
      setValue('settings.localIp', s.localIp, { shouldDirty: true });
      setValue('settings.peerIp', s.peerIp, { shouldDirty: true });
      setValue('settings.port', s.port, { shouldDirty: true });
      if (fillToken) setValue('settings.token', s.token, { shouldDirty: true });
    },
    [setValue],
  );

  useEffect(() => {
    if (!open) return;
    const blank = emptyRequest();
    reset(
      tunnel
        ? fromView(tunnel)
        : draft
          ? {
              ...blank,
              ...draft,
              settings: { ...blank.settings, ...draft.settings },
            }
          : blank,
    );
    if (!tunnel) void suggest(true);
  }, [open, tunnel, draft, reset, suggest]);

  useEffect(() => {
    if (!open || isTunnelEdition()) return;
    void HttpUtil.get<TunnelInboundPorts[]>('/panel/api/tunnels/inboundPorts', undefined, {
      silent: true,
    }).then((msg) => setInbounds(msg.success && Array.isArray(msg.obj) ? msg.obj : []));
  }, [open]);

  // A new tunnel takes each kind's usual dialer: the relay for layer 3, the client end for reverse.
  const previousKind = useRef(kind);
  useEffect(() => {
    if (previousKind.current === kind) return;
    previousKind.current = kind;
    if (!tunnel && backpack) setValue('settings.dialer', kind === 'l3' ? 'server' : 'client');
  }, [kind, backpack, tunnel, setValue]);

  // BackPack's direct tunnel, which runs when the relay dials, has four transports.
  useEffect(() => {
    const direct: readonly string[] = DIRECT_TRANSPORTS;
    if (kind !== 'reverse' || !relayDials || direct.includes(transport ?? '')) return;
    const nearest = (transport ?? '').replace(/mux$/, '');
    setValue('settings.transport', direct.includes(nearest) ? nearest : 'tcp');
  }, [kind, relayDials, transport, setValue]);

  // The server reads the lists and makes every check a save makes, so a port that is taken shows now.
  const checkSeq = useRef(0);
  const checkable =
    open && !!values.name && !('error' in forwards) && !('error' in reverseForwards);
  useEffect(() => {
    if (!checkable) return;
    const seq = ++checkSeq.current;
    const timer = setTimeout(() => {
      void HttpUtil.post<TunnelCheck>(
        '/panel/api/tunnels/check',
        {
          id: tunnel?.id ?? 0,
          tunnel: values,
          forwardsText,
          reverseForwardsText: reverseText,
        },
        { headers: { 'Content-Type': 'application/json' }, silent: true },
      ).then((msg) => {
        if (seq === checkSeq.current) setCheck(msg.success && msg.obj ? msg.obj : null);
      });
    }, 500);
    return () => clearTimeout(timer);
  }, [checkable, values, forwardsText, reverseText, tunnel]);

  async function onSubmit(values: TunnelRequest) {
    if ('error' in forwards || 'error' in reverseForwards) {
      setDirection('error' in forwards ? 'forwards' : 'reverse');
      return;
    }
    const body: TunnelRequest = {
      ...values,
      settings: {
        ...values.settings,
        forwards: withNotes(forwards.forwards, notes),
        reverseForwards: withNotes(reverseForwards.forwards, reverseNotes),
      },
    };
    setSaving(true);
    try {
      const url = tunnel ? `/panel/api/tunnels/update/${tunnel.id}` : '/panel/api/tunnels/add';
      const msg = await HttpUtil.post(url, body, {
        headers: { 'Content-Type': 'application/json' },
      });
      if (msg.success) onClose(true);
    } finally {
      setSaving(false);
    }
  }

  const needsRemote = kernel || (backpack && dialerOf(kind, dialer) === role);
  const showForwards = role === 'server' || !isTunnelEdition();
  const clientPorts = 'forwards' in reverseForwards ? reverseForwards.forwards : [];
  const relayPorts = 'forwards' in forwards ? forwards.forwards : [];
  const withReturn = kind === 'reverse' && clientPorts.length > 0;
  const proxyProtocolWorks =
    kind === 'reverse' && !relayDials && !['ws', 'wss', 'udp'].includes(transport ?? '');

  return (
    <Modal
      open={open}
      width={760}
      title={tunnel ? t('pages.tunnels.edit') : t('pages.tunnels.add')}
      okText={t('save')}
      confirmLoading={saving}
      onOk={handleSubmit(onSubmit)}
      onCancel={() => onClose(false)}
      destroyOnHidden
    >
      <FormProvider {...methods}>
        <Form layout="vertical">
          <Row gutter={12}>
            <Col xs={24} md={12}>
              <FormField name="name" label={t('pages.tunnels.name')} rules={{ required: true }}>
                <Input maxLength={64} placeholder="uk-relay" />
              </FormField>
            </Col>
            <Col xs={24} md={12}>
              <FormField
                name="kind"
                label={t('pages.tunnels.kind')}
                tooltip={t('pages.tunnels.kindHint')}
              >
                <Select
                  disabled={!!tunnel}
                  options={[
                    {
                      label: 'BackPack',
                      options: ['l3', 'reverse'].map((k) => ({
                        label: kindLabel(k),
                        value: k,
                      })),
                    },
                    {
                      label: t('pages.tunnels.kernelGroup'),
                      options: KERNEL_KINDS.map((k) => ({
                        label: kindLabel(k),
                        value: k,
                      })),
                    },
                  ]}
                />
              </FormField>
            </Col>
            <Col xs={24} md={12}>
              <FormField
                name="role"
                label={t('pages.tunnels.role')}
                tooltip={t('pages.tunnels.roleHint')}
              >
                <Select
                  disabled={!!tunnel}
                  options={[
                    { label: t('pages.tunnels.roleClient'), value: 'client' },
                    { label: t('pages.tunnels.roleServer'), value: 'server' },
                  ]}
                />
              </FormField>
            </Col>
            <Col xs={24} md={12}>
              <FormField name="enable" label={t('enable')} valueProp="checked">
                <Switch />
              </FormField>
            </Col>
          </Row>

          {!isTunnelEdition() && role === 'client' && (
            <FormField
              name="relayId"
              label={t('pages.tunnels.relay')}
              tooltip={t('pages.tunnels.relayHint')}
            >
              <Select
                options={[
                  { label: t('pages.tunnels.relayNone'), value: 0 },
                  ...relays.map((r) => ({ label: r.name, value: r.id })),
                ]}
              />
            </FormField>
          )}

          <Divider titlePlacement="start">{t('pages.tunnels.connection')}</Divider>
          <Row gutter={12}>
            {backpack && (
              <Col xs={24} md={12}>
                <FormField
                  name="settings.dialer"
                  label={t('pages.tunnels.dialer')}
                  tooltip={t('pages.tunnels.dialerHint')}
                >
                  <Select
                    options={[
                      {
                        label: t('pages.tunnels.dialerClient'),
                        value: 'client',
                      },
                      {
                        label: t('pages.tunnels.dialerServer'),
                        value: 'server',
                      },
                    ]}
                  />
                </FormField>
              </Col>
            )}
            {kind === 'reverse' && (
              <Col xs={24} md={12}>
                <FormField
                  name="settings.transport"
                  label={t('pages.tunnels.transport')}
                  tooltip={t('pages.tunnels.transportHint')}
                >
                  <Select
                    options={(relayDials ? DIRECT_TRANSPORTS : REVERSE_TRANSPORTS).map((v) => ({
                      label: v,
                      value: v,
                    }))}
                  />
                </FormField>
              </Col>
            )}
            {kind === 'l3' && (
              <Col xs={24} md={12}>
                <FormField
                  name="settings.carrier"
                  label={t('pages.tunnels.carrier')}
                  tooltip={t('pages.tunnels.carrierHint')}
                >
                  <Select options={L3_CARRIERS.map((v) => ({ label: v, value: v }))} />
                </FormField>
              </Col>
            )}
            {needsRemote && (
              <Col xs={24} md={12}>
                <FormField
                  name="settings.remoteAddr"
                  label={t('pages.tunnels.remoteAddr')}
                  tooltip={t('pages.tunnels.remoteAddrHint')}
                  rules={{ required: true }}
                >
                  <Input
                    placeholder={kernel || relayDials ? '198.51.100.7' : 'relay.example.com'}
                  />
                </FormField>
              </Col>
            )}
            {kernel && (
              <Col xs={24} md={12}>
                <FormField
                  name="settings.localAddr"
                  label={t('pages.tunnels.localAddr')}
                  tooltip={t('pages.tunnels.localAddrHint')}
                >
                  <Input placeholder={t('pages.tunnels.automatic')} />
                </FormField>
              </Col>
            )}
            {!kernel && (
              <>
                <Col xs={24} md={12}>
                  <FormField
                    name="settings.port"
                    label={t('pages.tunnels.port')}
                    tooltip={t('pages.tunnels.portHint')}
                  >
                    <InputNumber min={1} max={65535} style={{ width: '100%' }} />
                  </FormField>
                </Col>
                <Col xs={24} md={12}>
                  <Form.Item
                    htmlFor={`${uid}-token`}
                    label={t('pages.tunnels.token')}
                    tooltip={t('pages.tunnels.tokenHint')}
                  >
                    <Space.Compact block>
                      <FormField name="settings.token" noStyle>
                        <Input
                          id={`${uid}-token`}
                          spellCheck={false}
                          autoComplete="off"
                          style={{ width: 'calc(100% - 32px)' }}
                        />
                      </FormField>
                      <Button
                        aria-label={t('regenerate')}
                        icon={<ReloadOutlined aria-hidden />}
                        onClick={() => void suggest(true)}
                      />
                    </Space.Compact>
                  </Form.Item>
                </Col>
              </>
            )}
            <Col xs={24} md={12}>
              <FormField
                name="settings.publicAddr"
                label={t('pages.tunnels.publicAddr')}
                tooltip={t('pages.tunnels.publicAddrHint')}
              >
                <Input placeholder={t('pages.tunnels.automatic')} />
              </FormField>
            </Col>
          </Row>

          {backpack && (
            <Alert
              style={{ marginBottom: 16 }}
              type="info"
              showIcon
              title={t(
                relayDials ? 'pages.tunnels.flowRelayDials' : 'pages.tunnels.flowClientDials',
                {
                  port: port ?? '',
                },
              )}
              description={
                withReturn && port
                  ? t('pages.tunnels.flowReturn', { port: returnPort(port) })
                  : undefined
              }
            />
          )}

          {kind !== 'reverse' && (
            <>
              <Divider titlePlacement="start">{t('pages.tunnels.addressing')}</Divider>
              <Row gutter={12}>
                <Col xs={24} md={8}>
                  <FormField
                    name="settings.localIp"
                    label={t('pages.tunnels.localIp')}
                    tooltip={t('pages.tunnels.localIpHint')}
                    rules={{ required: true }}
                  >
                    <Input placeholder="10.80.0.2/30" />
                  </FormField>
                </Col>
                <Col xs={24} md={8}>
                  <FormField
                    name="settings.peerIp"
                    label={t('pages.tunnels.peerIp')}
                    rules={{ required: true }}
                  >
                    <Input placeholder="10.80.0.1" />
                  </FormField>
                </Col>
                <Col xs={24} md={8}>
                  <FormField name="settings.mtu" label="MTU" tooltip={t('pages.tunnels.mtuHint')}>
                    <InputNumber
                      min={0}
                      max={9000}
                      placeholder={t('pages.tunnels.automatic')}
                      style={{ width: '100%' }}
                    />
                  </FormField>
                </Col>
                {kernel && (
                  <>
                    <Col xs={24} md={8}>
                      <FormField name="settings.ttl" label="TTL">
                        <InputNumber
                          min={0}
                          max={255}
                          placeholder="255"
                          style={{ width: '100%' }}
                        />
                      </FormField>
                    </Col>
                    {kind.includes('gre') && (
                      <Col xs={24} md={8}>
                        <FormField
                          name="settings.key"
                          label={t('pages.tunnels.greKey')}
                          tooltip={t('pages.tunnels.greKeyHint')}
                        >
                          <InputNumber min={0} max={4294967295} style={{ width: '100%' }} />
                        </FormField>
                      </Col>
                    )}
                    <Col xs={24} md={8}>
                      <FormField
                        name="settings.nat"
                        label={t('pages.tunnels.nat')}
                        tooltip={t('pages.tunnels.natHint')}
                      >
                        <Select
                          options={[
                            {
                              label: t('pages.tunnels.natMasquerade'),
                              value: 'masquerade',
                            },
                            {
                              label: t('pages.tunnels.natPreserve'),
                              value: 'preserve',
                            },
                          ]}
                        />
                      </FormField>
                    </Col>
                  </>
                )}
              </Row>
              <Space>
                <Button
                  size="small"
                  icon={<ReloadOutlined aria-hidden />}
                  onClick={() => void suggest(false)}
                >
                  {t('pages.tunnels.suggestAddresses')}
                </Button>
              </Space>
            </>
          )}

          {proxyProtocolWorks && (
            <FormField
              name="settings.proxyProtocol"
              label={t('pages.tunnels.proxyProtocol')}
              tooltip={t('pages.tunnels.proxyProtocolHint')}
              valueProp="checked"
            >
              <Switch />
            </FormField>
          )}

          {showForwards && (
            <>
              <Divider titlePlacement="start">{t('pages.tunnels.portsTitle')}</Divider>
              <Segmented
                block
                style={{ marginBottom: 12 }}
                value={direction}
                onChange={(v) => setDirection(v as 'forwards' | 'reverse')}
                options={[
                  {
                    value: 'forwards',
                    label: `${t('pages.tunnels.forwards')} (${portCount(relayPorts)})`,
                  },
                  {
                    value: 'reverse',
                    label: `${t('pages.tunnels.reverseForwards')} (${portCount(clientPorts)})`,
                  },
                ]}
              />
              {direction === 'forwards' ? (
                <PortListField
                  label={t('pages.tunnels.forwardListen')}
                  hint={t('pages.tunnels.forwardsHint')}
                  text={forwardsText}
                  onChange={setForwardsText}
                  parsed={forwards}
                  kind={kind}
                  transport={listTransport}
                  engine={engine}
                  notes={notes}
                  onNotes={setNotes}
                  inbounds={inbounds}
                  placeholder="443, 2053-2096/both, 51820/udp, 8443:443"
                />
              ) : (
                <PortListField
                  label={t('pages.tunnels.reverseForwardListen')}
                  hint={t('pages.tunnels.reverseForwardsHint')}
                  text={reverseText}
                  onChange={setReverseText}
                  parsed={reverseForwards}
                  kind={kind}
                  transport={listTransport}
                  engine={engine}
                  notes={reverseNotes}
                  onNotes={setReverseNotes}
                  placeholder="9090:19090"
                />
              )}
              {kernel && relayPorts.some((f) => f.proto === 'esp') && direction === 'forwards' && (
                <Typography.Paragraph type="secondary">
                  {t('pages.tunnels.l2tpPresetHint')}
                </Typography.Paragraph>
              )}
              {checkable && (
                <PortCheckNotice
                  check={check}
                  canUse={(taken, free) => freePort(forwardsText, taken, free) !== null}
                  onUse={(taken, free) =>
                    setForwardsText(freePort(forwardsText, taken, free) ?? forwardsText)
                  }
                />
              )}
            </>
          )}

          {kernel && role === 'server' && (
            <Alert
              style={{ marginTop: 16 }}
              type="info"
              showIcon
              title={t('pages.tunnels.kernelServerHint')}
            />
          )}
        </Form>
      </FormProvider>
    </Modal>
  );
}
