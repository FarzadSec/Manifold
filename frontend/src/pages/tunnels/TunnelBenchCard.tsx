import { useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { useQueryClient } from "@tanstack/react-query";
import {
  Alert,
  Button,
  Card,
  Checkbox,
  Col,
  Empty,
  Form,
  Input,
  InputNumber,
  Modal,
  Popconfirm,
  Progress,
  Radio,
  Row,
  Select,
  Space,
  Switch,
  Table,
  Tag,
  Typography,
  message,
} from "antd";
import {
  CopyOutlined,
  DeleteOutlined,
  ExperimentOutlined,
  EyeOutlined,
  HistoryOutlined,
  LinkOutlined,
  PlayCircleOutlined,
  StopOutlined,
} from "@ant-design/icons";
import { FormProvider, useForm, useWatch } from "react-hook-form";

import { FormField } from "@/components/form/rhf";
import { keys } from "@/api/queryKeys";
import {
  useTunnelBenchHistoryQuery,
  useTunnelBenchQuery,
} from "@/api/queries/useTunnelBenchQuery";
import { useTunnelRelaysQuery } from "@/api/queries/useTunnelsQuery";
import type {
  BenchCandidate,
  BenchResult,
  TunnelBench,
  TunnelBenchGrant,
  TunnelBenchLink,
  TunnelBenchLinkRequest,
  TunnelBenchNote,
  TunnelBenchProfile,
  TunnelBenchReport,
  TunnelRequest,
} from "@/generated/types";
import { useDatepicker } from "@/hooks/useDatepicker";
import { useMediaQuery } from "@/hooks/useMediaQuery";
import { ClipboardManager, HttpUtil, IntlUtil, SizeFormatter } from "@/utils";
import { isTunnelEdition } from "@/utils/edition";
import {
  BENCH_FAMILIES,
  benchFamily,
  benchName,
  candidateFromKey,
  defaultPanelUrl,
  isolate,
} from "./benchInfo";
import BenchCreateModal from "./BenchCreateModal";
import BenchPathCard from "./BenchPathCard";
import BenchResultsTable from "./BenchResultsTable";

const BENCH_PORT_SPAN = 129;

interface TunnelBenchCardProps {
  // onOpenForm opens the tunnel form on this server's end of a result.
  onOpenForm: (draft: TunnelRequest) => void;
}

interface RunForm {
  code: string;
  profile: string;
  keys: string[];
  addr4: string;
  addr6: string;
}

export default function TunnelBenchCard({ onOpenForm }: TunnelBenchCardProps) {
  const { t } = useTranslation();
  const { isMobile } = useMediaQuery();
  const queryClient = useQueryClient();
  const [messageApi, contextHolder] = message.useMessage();
  const bench = useTunnelBenchQuery();
  const [linkOpen, setLinkOpen] = useState(false);
  const [runOpen, setRunOpen] = useState(false);
  const [historyOpen, setHistoryOpen] = useState(false);
  const [made, setMade] = useState<TunnelBenchLink | null>(null);
  const refresh = () =>
    queryClient.invalidateQueries({ queryKey: keys.tunnels.bench() });

  const state = bench.data;
  const active = state?.active ?? null;
  const link = state?.link ?? null;
  const shown = active ?? state?.last ?? null;

  async function cancel() {
    await HttpUtil.post("/panel/api/tunnels/bench/cancel");
    void refresh();
  }

  async function copy(text: string) {
    if (await ClipboardManager.copyText(text)) messageApi.success(t("copied"));
  }

  return (
    <Card
      size="small"
      style={{ marginTop: 16 }}
      title={
        <Space>
          <ExperimentOutlined aria-hidden />
          {t("pages.tunnels.bench.title")}
        </Space>
      }
      extra={
        <Space wrap>
          <Button
            type="primary"
            aria-label={t("pages.tunnels.bench.makeLink")}
            icon={<LinkOutlined aria-hidden />}
            disabled={!!active}
            onClick={() => {
              setMade(null);
              setLinkOpen(true);
            }}
          >
            {isMobile ? null : t("pages.tunnels.bench.makeLink")}
          </Button>
          <Button
            aria-label={t("pages.tunnels.bench.runLink")}
            icon={<PlayCircleOutlined aria-hidden />}
            disabled={!!active}
            onClick={() => setRunOpen(true)}
          >
            {isMobile ? null : t("pages.tunnels.bench.runLink")}
          </Button>
          <Button
            aria-label={t("pages.tunnels.bench.history")}
            icon={<HistoryOutlined aria-hidden />}
            onClick={() => setHistoryOpen(true)}
          >
            {isMobile ? null : t("pages.tunnels.bench.history")}
          </Button>
        </Space>
      }
    >
      {contextHolder}
      <Typography.Paragraph type="secondary">
        {t("pages.tunnels.bench.intro")}
      </Typography.Paragraph>

      {link && (
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 12 }}
          title={t("pages.tunnels.bench.waiting")}
          description={
            <LinkDetails
              link={link}
              onCopy={(c) => void copy(c)}
              onCancel={() => void cancel()}
            />
          }
        />
      )}

      {active && !link && (
        <BenchProgress report={active} onCancel={() => void cancel()} />
      )}
      {state?.grant?.given && !active && (
        <GrantNotice grant={state.grant} onRevoke={() => void cancel()} />
      )}

      {shown ? (
        <BenchReportView
          report={shown}
          grant={state?.grant}
          onOpenForm={onOpenForm}
        />
      ) : (
        !link && <Empty description={t("pages.tunnels.bench.empty")} />
      )}

      <MakeLinkModal
        open={linkOpen}
        made={made}
        onMade={(l) => {
          setMade(l);
          void refresh();
        }}
        onCopy={(c) => void copy(c)}
        onClose={() => setLinkOpen(false)}
      />
      <RunLinkModal
        open={runOpen}
        catalogue={state?.catalogue ?? []}
        profiles={state?.profiles ?? []}
        onClose={(started) => {
          setRunOpen(false);
          if (started) void refresh();
        }}
      />
      <HistoryModal
        open={historyOpen}
        grant={state?.grant}
        onClose={() => setHistoryOpen(false)}
        onOpenForm={onOpenForm}
      />
    </Card>
  );
}

function LinkDetails({
  link,
  onCopy,
  onCancel,
}: {
  link: TunnelBenchLink;
  onCopy: (code: string) => void;
  onCancel: () => void;
}) {
  const { t } = useTranslation();
  const { datepicker } = useDatepicker();
  return (
    <Space orientation="vertical" style={{ width: "100%" }}>
      <Input.TextArea
        aria-label={t("pages.tunnels.bench.code")}
        readOnly
        autoSize={{ minRows: 3, maxRows: 6 }}
        value={link.code}
        style={{ fontFamily: "monospace" }}
      />
      <Typography.Text type="secondary">
        {t("pages.tunnels.bench.expires", {
          time: isolate(IntlUtil.formatDate(link.expires, datepicker)),
        })}
      </Typography.Text>
      <Typography.Text type="secondary">
        {t("pages.tunnels.bench.ports", {
          from: isolate(link.port),
          to: isolate(link.port + BENCH_PORT_SPAN - 1),
        })}
      </Typography.Text>
      <Space wrap>
        <Button
          type="primary"
          icon={<CopyOutlined aria-hidden />}
          onClick={() => onCopy(link.code)}
        >
          {t("copy")}
        </Button>
        <Button danger icon={<StopOutlined aria-hidden />} onClick={onCancel}>
          {t("pages.tunnels.bench.withdraw")}
        </Button>
      </Space>
    </Space>
  );
}

// GrantNotice is shown on the server whose link let the other one set up its end here.
function GrantNotice({
  grant,
  onRevoke,
}: {
  grant: TunnelBenchGrant;
  onRevoke: () => void;
}) {
  const { t } = useTranslation();
  const { datepicker } = useDatepicker();
  return (
    <Alert
      type="info"
      showIcon
      style={{ marginBottom: 12 }}
      title={t("pages.tunnels.bench.granted", {
        peer: isolate(grant.peer),
        time: isolate(IntlUtil.formatDate(grant.until, datepicker)),
      })}
      action={
        <Button size="small" danger onClick={onRevoke}>
          {t("pages.tunnels.bench.revoke")}
        </Button>
      }
    />
  );
}

function useDuration() {
  const { t } = useTranslation();
  return (seconds: number) =>
    seconds < 90
      ? t("pages.tunnels.bench.seconds", {
          n: isolate(Math.max(1, Math.round(seconds))),
        })
      : t("pages.tunnels.bench.minutesLeft", {
          n: isolate(Math.round(seconds / 60)),
        });
}

function BenchProgress({
  report,
  onCancel,
}: {
  report: TunnelBenchReport;
  onCancel: () => void;
}) {
  const { t } = useTranslation();
  const duration = useDuration();
  const percent =
    report.total > 0 ? Math.round((report.done * 100) / report.total) : 0;
  const current = report.current
    ? benchName(candidateFromKey(report.current))
    : "";
  return (
    <Card size="small" style={{ marginBottom: 12 }}>
      <Space orientation="vertical" style={{ width: "100%" }}>
        <Space wrap>
          <Typography.Text strong>
            {report.stage
              ? t(`pages.tunnels.bench.stageNames.${report.stage}`)
              : ""}
          </Typography.Text>
          {report.round > 0 && (
            <Tag>
              {t("pages.tunnels.bench.round", {
                n: isolate(report.round),
                of: isolate(report.rounds),
              })}
            </Tag>
          )}
          {(current || report.phase) && (
            <Tag color="processing">
              <bdi dir="ltr">{current}</bdi>
              {current && report.phase ? " · " : ""}
              {report.phase
                ? t(`pages.tunnels.bench.phases.${report.phase}`)
                : ""}
            </Tag>
          )}
        </Space>
        <Progress
          percent={percent}
          status="active"
          format={() =>
            t("pages.tunnels.bench.progress", {
              done: report.done,
              total: report.total,
            })
          }
        />
        <Space wrap separator="·">
          {report.leftSeconds > 0 && (
            <Typography.Text>
              {t("pages.tunnels.bench.left", {
                time: duration(report.leftSeconds),
              })}
            </Typography.Text>
          )}
          <Typography.Text type="secondary">
            {t("pages.tunnels.bench.movedOf", {
              bytes: isolate(SizeFormatter.sizeFormat(report.bytes)),
              most: isolate(SizeFormatter.sizeFormat(report.maxBytes)),
            })}
          </Typography.Text>
          <Typography.Text type="secondary">
            {t("pages.tunnels.bench.peer", { peer: isolate(report.peer) })}
          </Typography.Text>
          {!report.initiator && (
            <Typography.Text type="secondary">
              {t("pages.tunnels.bench.ranThere")}
            </Typography.Text>
          )}
        </Space>
        <Popconfirm
          title={t("pages.tunnels.bench.cancelConfirm")}
          onConfirm={onCancel}
        >
          <Button danger icon={<StopOutlined aria-hidden />}>
            {t("pages.tunnels.bench.cancel")}
          </Button>
        </Popconfirm>
      </Space>
    </Card>
  );
}

function BenchNotes({
  notes,
  warnings,
}: {
  notes: TunnelBenchNote[];
  warnings: string[];
}) {
  const { t } = useTranslation();
  if (notes.length + warnings.length === 0) return null;
  const text = (n: TunnelBenchNote) =>
    t(`pages.tunnels.bench.noteTexts.${n.code}`, {
      where: n.side ? t(`pages.tunnels.bench.sideNames.${n.side}`) : "",
      value: isolate(Math.round(n.value ?? 0)),
    });
  return (
    <Alert
      type="warning"
      showIcon
      title={t("pages.tunnels.bench.notes")}
      description={
        <ul style={{ margin: 0, paddingInlineStart: 18 }}>
          {notes.map((n) => (
            <li key={`${n.code}:${n.side ?? ""}`}>
              {text(n)}
              {n.text && (
                <Typography.Text
                  type="secondary"
                  dir="ltr"
                  style={{ display: "block" }}
                >
                  {n.text}
                </Typography.Text>
              )}
            </li>
          ))}
          {warnings.map((w) => (
            <li key={w}>{w}</li>
          ))}
        </ul>
      }
    />
  );
}

// BenchReportView shows a test's outcome: what the path does, and every tunnel best first,
// each with a button that makes it.
export function BenchReportView({
  report,
  grant,
  onOpenForm,
}: {
  report: TunnelBenchReport;
  grant?: TunnelBenchGrant | null;
  onOpenForm: (draft: TunnelRequest) => void;
}) {
  const { t } = useTranslation();
  const { datepicker } = useDatepicker();
  const relays = useTunnelRelaysQuery();
  const [creating, setCreating] = useState<BenchResult | null>(null);
  const finished = report.state !== "running" && report.state !== "waiting";
  const known = report.errorCode && report.errorCode !== "other";

  return (
    <Space orientation="vertical" size={12} style={{ width: "100%" }}>
      {finished && (
        <Space wrap>
          <Tag
            color={
              report.state === "done"
                ? "success"
                : report.state === "failed"
                  ? "error"
                  : "default"
            }
          >
            {t(`pages.tunnels.bench.states.${report.state}`)}
          </Tag>
          <Typography.Text type="secondary">
            {IntlUtil.formatDate(report.finishedAt, datepicker)}
          </Typography.Text>
          <Typography.Text type="secondary">
            {t("pages.tunnels.bench.peer", { peer: isolate(report.peer) })}
          </Typography.Text>
          <Typography.Text type="secondary">
            {t("pages.tunnels.bench.moved", {
              bytes: isolate(SizeFormatter.sizeFormat(report.bytes)),
            })}
          </Typography.Text>
        </Space>
      )}
      {report.error && (
        <Alert
          type="error"
          showIcon
          title={
            known
              ? t(`pages.tunnels.bench.errors.${report.errorCode}`)
              : report.error
          }
          description={
            known ? (
              <Typography.Text type="secondary" dir="ltr">
                {report.error}
              </Typography.Text>
            ) : undefined
          }
        />
      )}
      <BenchPathCard report={report} />
      <BenchNotes notes={report.notes ?? []} warnings={report.warnings ?? []} />
      {report.results.length > 0 && (
        <BenchResultsTable
          results={report.results}
          tuning={report.tuning}
          onCreate={finished ? setCreating : undefined}
        />
      )}
      {creating && (
        <BenchCreateModal
          report={report}
          result={creating}
          relays={relays.data ?? []}
          grant={grant}
          onClose={() => setCreating(null)}
          onOpenForm={(draft) => {
            setCreating(null);
            onOpenForm(draft);
          }}
        />
      )}
    </Space>
  );
}

// Shown whichever side makes the link: both sides send traffic into each other while a test runs.
function TestTrustNotice() {
  const { t } = useTranslation();
  return (
    <Alert
      type="warning"
      showIcon
      style={{ marginBottom: 12 }}
      title={t("pages.tunnels.bench.testTrust")}
    />
  );
}

function MakeLinkModal({
  open,
  made,
  onMade,
  onCopy,
  onClose,
}: {
  open: boolean;
  made: TunnelBenchLink | null;
  onMade: (link: TunnelBenchLink) => void;
  onCopy: (code: string) => void;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const methods = useForm<TunnelBenchLinkRequest>();
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (!open) return;
    methods.reset({
      role: isTunnelEdition() ? "server" : "client",
      url: defaultPanelUrl(window.location, window.X_UI_BASE_PATH ?? "/"),
      addr4: "",
      addr6: "",
      minutes: 30,
      allow: false,
    });
  }, [open, methods]);

  async function submit(values: TunnelBenchLinkRequest) {
    setSaving(true);
    try {
      const msg = await HttpUtil.post<TunnelBenchLink>(
        "/panel/api/tunnels/bench/link",
        values,
        {
          headers: { "Content-Type": "application/json" },
        },
      );
      if (msg.success && msg.obj) onMade(msg.obj);
    } finally {
      setSaving(false);
    }
  }

  return (
    <Modal
      open={open}
      width={640}
      title={t("pages.tunnels.bench.makeLink")}
      okText={t("pages.tunnels.bench.create")}
      okButtonProps={{ style: made ? { display: "none" } : undefined }}
      cancelText={made ? t("close") : t("cancel")}
      confirmLoading={saving}
      onOk={methods.handleSubmit(submit)}
      onCancel={onClose}
      destroyOnHidden
    >
      {made ? (
        <Space orientation="vertical" style={{ width: "100%" }}>
          <Typography.Paragraph type="secondary">
            {t("pages.tunnels.bench.linkHint")}
          </Typography.Paragraph>
          <LinkDetails link={made} onCopy={onCopy} onCancel={onClose} />
        </Space>
      ) : (
        <FormProvider {...methods}>
          <TestTrustNotice />
          <Form layout="vertical">
            <FormField name="role" label={t("pages.tunnels.bench.side")}>
              <Radio.Group
                options={[
                  {
                    value: "client",
                    label: t("pages.tunnels.bench.sideClient"),
                  },
                  {
                    value: "server",
                    label: t("pages.tunnels.bench.sideServer"),
                  },
                ]}
              />
            </FormField>
            <FormField
              name="url"
              label={t("pages.tunnels.bench.panelUrl")}
              tooltip={t("pages.tunnels.bench.panelUrlHint")}
            >
              <Input placeholder="https://panel.example.com:2053/path/" />
            </FormField>
            <Row gutter={12}>
              <Col xs={24} md={12}>
                <FormField
                  name="addr4"
                  label={t("pages.tunnels.bench.addr4")}
                  tooltip={t("pages.tunnels.bench.addrHint")}
                >
                  <Input placeholder={t("pages.tunnels.automatic")} />
                </FormField>
              </Col>
              <Col xs={24} md={12}>
                <FormField
                  name="addr6"
                  label={t("pages.tunnels.bench.addr6")}
                  tooltip={t("pages.tunnels.bench.addrHint")}
                >
                  <Input placeholder={t("pages.tunnels.automatic")} />
                </FormField>
              </Col>
            </Row>
            <FormField name="minutes" label={t("pages.tunnels.bench.minutes")}>
              <InputNumber min={5} max={1440} />
            </FormField>
            <FormField
              name="allow"
              label={t("pages.tunnels.bench.allow")}
              extra={
                <>
                  {t("pages.tunnels.bench.allowHint")}{" "}
                  <Typography.Text type="warning">
                    {t("pages.tunnels.bench.allowTrust")}
                  </Typography.Text>
                </>
              }
              valueProp="checked"
            >
              <Switch />
            </FormField>
          </Form>
        </FormProvider>
      )}
    </Modal>
  );
}

// What a test of so many tunnels takes: the profile's own share and one for each of them.
function costOf(p: TunnelBenchProfile, tunnels: number) {
  return {
    bytes: p.baseBytes + tunnels * p.candidateBytes,
    minutes: Math.ceil((p.baseSeconds + tunnels * p.candidateSeconds) / 60),
  };
}

function RunLinkModal({
  open,
  catalogue,
  profiles,
  onClose,
}: {
  open: boolean;
  catalogue: BenchCandidate[];
  profiles: TunnelBenchProfile[];
  onClose: (started: boolean) => void;
}) {
  const { t } = useTranslation();
  const methods = useForm<RunForm>();
  const [saving, setSaving] = useState(false);
  const chosen = useWatch({ control: methods.control, name: "keys" }) ?? [];
  const code = useWatch({ control: methods.control, name: "code" }) ?? "";
  const profileName = useWatch({ control: methods.control, name: "profile" });
  const chosenProfile = profiles.find((p) => p.name === profileName);

  useEffect(() => {
    if (!open) return;
    methods.reset({
      code: "",
      profile: "standard",
      keys: catalogue.map((c) => c.key),
      addr4: "",
      addr6: "",
    });
  }, [open, methods, catalogue]);

  const families = useMemo(
    () =>
      BENCH_FAMILIES.map((family) => ({
        family,
        options: catalogue
          .filter((c) => benchFamily(c.kind) === family)
          .map((c) => ({
            value: c.key,
            label:
              c.kind === "l3"
                ? `${c.carrier} · ${c.dialer === "client" ? t("pages.tunnels.bench.dialsClient") : t("pages.tunnels.bench.dialsServer")}`
                : c.kind === "reverse"
                  ? (c.transport ?? "")
                  : benchName(c),
          })),
      })),
    [catalogue, t],
  );

  async function submit(values: RunForm) {
    setSaving(true);
    try {
      const msg = await HttpUtil.post(
        "/panel/api/tunnels/bench/start",
        {
          code: values.code.trim(),
          profile: values.profile,
          keys: values.keys,
          addr4: values.addr4.trim(),
          addr6: values.addr6.trim(),
        },
        { headers: { "Content-Type": "application/json" } },
      );
      if (msg.success) onClose(true);
    } finally {
      setSaving(false);
    }
  }

  const setFamily = (family: string, on: boolean) => {
    const keysOf =
      families.find((f) => f.family === family)?.options.map((o) => o.value) ??
      [];
    const rest = chosen.filter((k) => !keysOf.includes(k));
    methods.setValue("keys", on ? [...rest, ...keysOf] : rest, {
      shouldDirty: true,
    });
  };

  return (
    <Modal
      open={open}
      width={720}
      title={t("pages.tunnels.bench.runLink")}
      okText={t("pages.tunnels.bench.start")}
      okButtonProps={{
        disabled:
          !code.trim().startsWith("manifold-tunnel-test://") ||
          chosen.length === 0,
      }}
      confirmLoading={saving}
      onOk={methods.handleSubmit(submit)}
      onCancel={() => onClose(false)}
      destroyOnHidden
    >
      <Typography.Paragraph type="secondary">
        {t("pages.tunnels.bench.runHint")}
      </Typography.Paragraph>
      <TestTrustNotice />
      <FormProvider {...methods}>
        <Form layout="vertical">
          <FormField
            name="code"
            label={t("pages.tunnels.bench.code")}
            rules={{ required: true }}
          >
            <Input.TextArea
              autoSize={{ minRows: 3, maxRows: 6 }}
              placeholder="manifold-tunnel-test://..."
              style={{ fontFamily: "monospace" }}
            />
          </FormField>
          <FormField
            name="profile"
            label={t("pages.tunnels.bench.profile")}
            extra={
              chosenProfile && (
                <>
                  {t(`pages.tunnels.bench.profileHints.${chosenProfile.name}`)}{" "}
                  <Typography.Text strong>
                    {t("pages.tunnels.bench.profileDetail", {
                      minutes: isolate(
                        costOf(chosenProfile, chosen.length).minutes,
                      ),
                      bytes: isolate(
                        SizeFormatter.sizeFormat(
                          costOf(chosenProfile, chosen.length).bytes,
                        ),
                      ),
                    })}
                  </Typography.Text>
                </>
              )
            }
          >
            <Select
              options={profiles.map((p) => ({
                value: p.name,
                label: t(`pages.tunnels.bench.profiles.${p.name}`),
              }))}
            />
          </FormField>
          <Row gutter={12}>
            <Col xs={24} md={12}>
              <FormField
                name="addr4"
                label={t("pages.tunnels.bench.addr4")}
                tooltip={t("pages.tunnels.bench.addrHint")}
              >
                <Input placeholder={t("pages.tunnels.automatic")} />
              </FormField>
            </Col>
            <Col xs={24} md={12}>
              <FormField
                name="addr6"
                label={t("pages.tunnels.bench.addr6")}
                tooltip={t("pages.tunnels.bench.addrHint")}
              >
                <Input placeholder={t("pages.tunnels.automatic")} />
              </FormField>
            </Col>
          </Row>
          <Typography.Text strong>
            {t("pages.tunnels.bench.tunnels")}
          </Typography.Text>
          {families.map(({ family, options }) => {
            const on = options.filter((o) => chosen.includes(o.value)).length;
            return (
              <div key={family} style={{ marginTop: 8 }}>
                <Checkbox
                  checked={on === options.length && on > 0}
                  indeterminate={on > 0 && on < options.length}
                  onChange={(e) => setFamily(family, e.target.checked)}
                >
                  <Typography.Text strong>
                    {t(`pages.tunnels.bench.families.${family}`)}
                  </Typography.Text>
                </Checkbox>
                <div style={{ paddingInlineStart: 24, marginTop: 4 }}>
                  <Checkbox.Group
                    options={options}
                    value={chosen}
                    onChange={(next) =>
                      methods.setValue(
                        "keys",
                        [
                          ...chosen.filter(
                            (k) => !options.some((o) => o.value === k),
                          ),
                          ...(next as string[]),
                        ],
                        { shouldDirty: true },
                      )
                    }
                  />
                </div>
              </div>
            );
          })}
        </Form>
      </FormProvider>
    </Modal>
  );
}

function HistoryModal({
  open,
  grant,
  onClose,
  onOpenForm,
}: {
  open: boolean;
  grant?: TunnelBenchGrant | null;
  onClose: () => void;
  onOpenForm: (draft: TunnelRequest) => void;
}) {
  const { t } = useTranslation();
  const { datepicker } = useDatepicker();
  const queryClient = useQueryClient();
  const history = useTunnelBenchHistoryQuery(open);
  const [report, setReport] = useState<TunnelBenchReport | null>(null);

  async function view(row: TunnelBench) {
    const msg = await HttpUtil.get<TunnelBenchReport>(
      `/panel/api/tunnels/bench/report/${row.id}`,
    );
    if (msg.success && msg.obj) setReport(msg.obj);
  }

  async function remove(row: TunnelBench) {
    await HttpUtil.post(`/panel/api/tunnels/bench/del/${row.id}`);
    void queryClient.invalidateQueries({
      queryKey: keys.tunnels.benchHistory(),
    });
  }

  return (
    <Modal
      open={open}
      width={report ? 1100 : 760}
      title={t("pages.tunnels.bench.history")}
      footer={null}
      onCancel={() => {
        setReport(null);
        onClose();
      }}
      destroyOnHidden
    >
      {report ? (
        <Space orientation="vertical" style={{ width: "100%" }}>
          <Button onClick={() => setReport(null)}>
            {t("pages.tunnels.bench.back")}
          </Button>
          <BenchReportView
            report={report}
            grant={grant}
            onOpenForm={(draft) => {
              setReport(null);
              onClose();
              onOpenForm(draft);
            }}
          />
        </Space>
      ) : (
        <Table<TunnelBench>
          rowKey="id"
          size="small"
          loading={history.isLoading}
          dataSource={history.data ?? []}
          pagination={{ pageSize: 10, hideOnSinglePage: true }}
          scroll={{ x: "max-content" }}
          locale={{ emptyText: t("pages.tunnels.bench.historyEmpty") }}
          columns={[
            {
              title: t("pages.tunnels.bench.columns.when"),
              key: "when",
              render: (_, r) =>
                IntlUtil.formatDate(r.finishedAt || r.createdAt, datepicker),
            },
            {
              title: t("pages.tunnels.bench.columns.peer"),
              dataIndex: "peer",
            },
            {
              title: t("pages.tunnels.bench.columns.state"),
              key: "state",
              render: (_, r) => (
                <Space size={4}>
                  <Tag>{t(`pages.tunnels.bench.states.${r.state}`)}</Tag>
                  {r.initiator && (
                    <Tag color="blue">{t("pages.tunnels.bench.ranHere")}</Tag>
                  )}
                </Space>
              ),
            },
            {
              title: t("pages.tunnels.bench.best"),
              key: "best",
              render: (_, r) =>
                r.best ? (
                  <bdi dir="ltr">{benchName(candidateFromKey(r.best))}</bdi>
                ) : (
                  "-"
                ),
            },
            {
              title: t("pages.tunnels.actions"),
              key: "actions",
              render: (_, r) => (
                <Space size={4}>
                  <Button
                    type="text"
                    aria-label={t("pages.tunnels.bench.view")}
                    icon={<EyeOutlined aria-hidden />}
                    onClick={() => void view(r)}
                  />
                  <Popconfirm
                    title={t("pages.tunnels.bench.deleteConfirm")}
                    onConfirm={() => void remove(r)}
                  >
                    <Button
                      type="text"
                      danger
                      aria-label={t("delete")}
                      icon={<DeleteOutlined aria-hidden />}
                    />
                  </Popconfirm>
                </Space>
              ),
            },
          ]}
        />
      )}
    </Modal>
  );
}
