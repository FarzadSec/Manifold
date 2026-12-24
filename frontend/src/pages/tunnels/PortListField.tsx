import { useId, useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Dropdown, Flex, Form, Input, Space, Tag, Typography } from 'antd';
import type { MenuProps } from 'antd';
import { DownOutlined } from '@ant-design/icons';

import type { PortForward, TunnelInboundPorts } from '@/generated/types';
import {
  COMMON_PORT_SETS,
  addPorts,
  inboundFamily,
  portCount,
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
  engine: number;
  // inbounds offers this server's inbounds as presets; they are the client end's services.
  inbounds?: TunnelInboundPorts[];
  placeholder: string;
}

const PROTO_LABEL: Record<string, string> = {
  tcp: 'TCP',
  udp: 'UDP',
  both: 'TCP+UDP',
};

function previewOf(f: PortForward): string {
  if (f.proto === 'esp') return 'ESP';
  const target = f.target ? ` → ${f.target}` : '';
  return `${f.listen}${target} ${PROTO_LABEL[f.proto ?? 'tcp'] ?? ''}`;
}

// PortListField edits one direction's forwards as a typed list, with what it will forward.
export default function PortListField({
  label,
  hint,
  text,
  onChange,
  parsed,
  kind,
  transport,
  engine,
  inbounds,
  placeholder,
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
                      engine,
                    ),
                  ),
              },
            ]
          : []),
        ...list.map((ib) => ({
          key: `inbound-${ib.id}`,
          label: `${ib.remark || ib.tag} · ${ib.port}`,
          onClick: () => onChange(addPorts(text, ib.forwards, kind, transport, engine)),
        })),
      ],
    }));
  }, [inbounds, kind, transport, engine, onChange, t, text]);

  const setMenu: MenuProps['items'] = COMMON_PORT_SETS.map((set, i) => ({
    key: `set-${i}`,
    label: set.labelKey ? t(set.labelKey) : set.label,
    onClick: () => onChange(addPorts(text, set.forwards, kind, transport, engine)),
  }));

  const error = 'error' in parsed ? parsed.error : null;
  const forwards = 'forwards' in parsed ? parsed.forwards : [];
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
      {!error && forwards.length > 0 && (
        <Flex wrap gap={4} align="center" style={{ marginBottom: 8 }}>
          {forwards.map((f) => (
            <Tag key={`${f.listen}/${f.proto}`} dir="ltr">
              {previewOf(f)}
            </Tag>
          ))}
          <Typography.Text type="secondary">
            {t('pages.tunnels.portsCount', { count: portCount(forwards) })}
          </Typography.Text>
        </Flex>
      )}
    </>
  );
}
