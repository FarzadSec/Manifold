import { useId, useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Dropdown, Flex, Form, Input, Space, Switch, Tag, Typography } from 'antd';
import type { MenuProps } from 'antd';
import { DownOutlined } from '@ant-design/icons';

import type { PortForward, TunnelInboundPorts } from '@/generated/types';
import {
  COMMON_PORT_SETS,
  addPorts,
  formatPortList,
  forwardText,
  inboundFamily,
  noteKey,
  portCount,
  type PortListMore,
  type PortListResult,
} from './portList';

interface PortListFieldProps {
  label: string;
  hint: string;
  text: string;
  onChange: (text: string) => void;
  parsed: PortListResult;
  kind: string;
  transport: string;
  // more is what else of the tunnel its list depends on.
  more?: PortListMore;
  // inbounds offers this server's inbounds as presets; they are the client end's services.
  inbounds?: TunnelInboundPorts[];
  placeholder: string;
  // notes are kept beside the list, by noteKey; without onNotes the ports show as plain tags.
  notes?: Record<string, string>;
  onNotes?: (notes: Record<string, string>) => void;
}

const NOTE_MAX = 80;

// PortListField edits one direction's forwards as a typed list, with what it will forward.
export default function PortListField({
  label,
  hint,
  text,
  onChange,
  parsed,
  kind,
  transport,
  more,
  inbounds,
  placeholder,
  notes = {},
  onNotes,
}: PortListFieldProps) {
  const { t } = useTranslation();
  const id = useId();

  const inboundMenu = useMemo<MenuProps['items']>(() => {
    if (!inbounds || inbounds.length === 0) return [];
    const families = new Map<string, TunnelInboundPorts[]>();
    for (const ib of inbounds) {
      const family = inboundFamily(ib.protocol);
      families.set(family, [...(families.get(family) ?? []), ib]);
    }
    return [...families.entries()].map(([family, list]) => ({
      key: family,
      type: 'group' as const,
      label: family,
      children: [
        ...(list.length > 1
          ? [
              {
                key: `all-${family}`,
                label: t('pages.tunnels.allInbounds', { protocol: family }),
                onClick: () =>
                  onChange(
                    addPorts(
                      text,
                      list.flatMap((ib) => ib.forwards),
                      kind,
                      transport,
                      more,
                    ),
                  ),
              },
            ]
          : []),
        ...list.map((ib) => ({
          key: `inbound-${ib.id}`,
          label: `${ib.remark || ib.tag} · ${ib.port}`,
          onClick: () => onChange(addPorts(text, ib.forwards, kind, transport, more)),
        })),
      ],
    }));
  }, [inbounds, kind, transport, more, onChange, t, text]);

  const setMenu: MenuProps['items'] = COMMON_PORT_SETS.map((set, i) => ({
    key: `set-${i}`,
    label: set.labelKey ? t(set.labelKey) : set.label,
    onClick: () => onChange(addPorts(text, set.forwards, kind, transport, more)),
  }));

  const error = 'error' in parsed ? parsed.error : null;
  const forwards = 'forwards' in parsed ? parsed.forwards : [];
  const turn = (at: number, on: boolean) =>
    onChange(formatPortList(forwards.map((f, i) => (i === at ? { ...f, off: !on } : f))));
  return (
    <>
      <Typography.Paragraph type="secondary">{hint}</Typography.Paragraph>
      <Form.Item
        htmlFor={id}
        label={label}
        tooltip={t('pages.tunnels.portsSyntax')}
        validateStatus={error ? 'error' : undefined}
        help={error ? t(`pages.tunnels.portErrors.${error.key}`, error.params) : undefined}
      >
        <Input.TextArea
          id={id}
          value={text}
          onChange={(e) => onChange(e.target.value)}
          placeholder={placeholder}
          autoSize={{ minRows: 2, maxRows: 8 }}
          spellCheck={false}
          dir="ltr"
        />
      </Form.Item>
      <Space wrap style={{ marginBottom: 12 }}>
        {inboundMenu && inboundMenu.length > 0 && (
          <Dropdown menu={{ items: inboundMenu }} trigger={['click']}>
            <Button size="small">
              {t('pages.tunnels.fromInbounds')} <DownOutlined aria-hidden />
            </Button>
          </Dropdown>
        )}
        <Dropdown menu={{ items: setMenu }} trigger={['click']}>
          <Button size="small">
            {t('pages.tunnels.commonSets')} <DownOutlined aria-hidden />
          </Button>
        </Dropdown>
      </Space>
      {!error && forwards.length > 0 && !onNotes && (
        <Flex wrap gap={4} align="center" style={{ marginBottom: 8 }}>
          {forwards.map((f) => (
            <Tag key={noteKey(f)} dir="ltr">
              {forwardText(f)}
            </Tag>
          ))}
        </Flex>
      )}
      {!error && forwards.length > 0 && onNotes && (
        <Flex
          vertical
          gap={4}
          role="list"
          aria-label={t('pages.tunnels.portsTitle')}
          style={{ maxHeight: 260, overflowY: 'auto', marginBottom: 8 }}
        >
          {forwards.map((f, i) => (
            <ForwardRow
              key={`${i}-${noteKey(f)}`}
              forward={f}
              note={notes[noteKey(f)] ?? ''}
              onTurn={(on) => turn(i, on)}
              onNote={(note) => onNotes({ ...notes, [noteKey(f)]: note })}
            />
          ))}
        </Flex>
      )}
      {!error && forwards.length > 0 && (
        <Typography.Paragraph type="secondary" style={{ marginBottom: 8 }}>
          {t('pages.tunnels.portsCount', { count: portCount(forwards) })}
        </Typography.Paragraph>
      )}
      {forwards.some((f) => f.host && !f.off) && (
        <Typography.Paragraph type="warning" style={{ marginBottom: 8 }}>
          {t('pages.tunnels.hostExposes')}
        </Typography.Paragraph>
      )}
    </>
  );
}

function ForwardRow({
  forward,
  note,
  onTurn,
  onNote,
}: {
  forward: PortForward;
  note: string;
  onTurn: (on: boolean) => void;
  onNote: (note: string) => void;
}) {
  const { t } = useTranslation();
  const text = forwardText(forward);
  return (
    <Flex role="listitem" align="center" gap={8}>
      <Switch
        size="small"
        checked={!forward.off}
        onChange={onTurn}
        aria-label={t('pages.tunnels.portOn', { port: text })}
      />
      <Typography.Text delete={forward.off} type={forward.off ? 'secondary' : undefined}>
        <bdi dir="ltr" style={{ whiteSpace: 'nowrap' }}>
          {text}
        </bdi>
      </Typography.Text>
      <Input
        size="small"
        variant="filled"
        maxLength={NOTE_MAX}
        value={note}
        onChange={(e) => onNote(e.target.value)}
        placeholder={t('pages.tunnels.portNote')}
        aria-label={t('pages.tunnels.portNoteOf', { port: text })}
        style={{ flex: 1, minWidth: 80, maxWidth: 320 }}
      />
    </Flex>
  );
}
