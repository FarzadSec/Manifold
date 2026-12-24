import { useId, useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { Form, Select, Space, Tag, Typography } from 'antd';

import { PROTOCOLS, PROTOCOL_FAMILIES, protocolOf } from './protocols';

// aboutKey is the key of a protocol's own line: tcpmux, or direct_pck beside pck.
const aboutKey = (id: string) => {
  const [kind, name] = id.split(':');
  if (!name) return kind;
  return (kind === 'l3' ? `direct_${name}` : name).replace(/-/g, '_');
};

interface ProtocolFieldProps {
  value: string;
  onChange: (id: string) => void;
  editing: boolean;
}

// ProtocolField is what carries the tunnel, by family, each with a line on what it is for and needs.
export default function ProtocolField({ value, onChange, editing }: ProtocolFieldProps) {
  const { t } = useTranslation();
  const id = useId();
  const about = (p: string) => t(`pages.tunnels.about.${aboutKey(p)}`);
  // A kernel link and a BackPack tunnel are rows of different kinds, so one that exists stays what it is.
  const fixed = editing && !value.includes(':');
  const options = useMemo(
    () =>
      PROTOCOL_FAMILIES.map((family) => ({
        label: t(`pages.tunnels.families.${family}`),
        title: `${family}`,
        options: PROTOCOLS.filter((p) => p.family === family)
          .filter((p) => !editing || p.id.includes(':') !== fixed)
          .map((p) => ({ label: p.label, value: p.id, title: p.label })),
      })).filter((group) => group.options.length > 0),
    [t, editing, fixed],
  );
  const chosen = protocolOf(value);
  return (
    <Form.Item
      htmlFor={id}
      label={t('pages.tunnels.protocol')}
      tooltip={t('pages.tunnels.protocolHint')}
      extra={chosen ? about(value) : undefined}
    >
      <Select
        id={id}
        value={value}
        onChange={onChange}
        disabled={fixed}
        options={options}
        showSearch={{
          filterOption: (text, option) => {
            const p = String((option as { value?: string } | undefined)?.value ?? '');
            return `${option?.label ?? ''} ${p} ${p && about(p)}`
              .toLowerCase()
              .includes(text.toLowerCase());
          },
        }}
        listHeight={420}
        optionRender={(option) => (
          <Space orientation="vertical" size={0} style={{ width: '100%' }}>
            <Space size={6}>
              <bdi dir="ltr">{option.label}</bdi>
              {protocolOf(String(option.value))?.tcpOnly && (
                <Tag style={{ marginInlineEnd: 0 }}>{t('pages.tunnels.tcpOnly')}</Tag>
              )}
            </Space>
            <Typography.Text
              type="secondary"
              style={{
                fontSize: 12,
                whiteSpace: 'normal',
                fontWeight: 'normal',
              }}
            >
              {about(String(option.value))}
            </Typography.Text>
          </Space>
        )}
      />
    </Form.Item>
  );
}
