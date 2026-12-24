import { useTranslation } from 'react-i18next';
import { Col, Form, Input, InputNumber, Row, Select, Space, Switch } from 'antd';
import { useFormContext, useWatch } from 'react-hook-form';

import { selectTagRender } from '@/components/form/SelectTag';
import { FormField } from '@/components/form/rhf';
import type { TunnelRequest } from '@/generated/types';
import type { Protocol } from './protocols';

// FEC_CHOICES are parity packets for data packets, from light to heavy.
const FEC_CHOICES = ['10+1', '10+3', '10+5', '5+3'];

const SPOOF_PROFILES = ['udp', 'icmp', 'tcp', 'icmpv6', 'proto58', 'ipip', 'gre'];

// COVERS are chameleon's disguises that can wait on a port of their own, in the engine's order.
const COVERS = ['sudoku', 'entropy', 'stealth+'];

// EngineOptions are BackPack 2's own settings, each only where the chosen protocol takes it.
export default function EngineOptions({ protocol }: { protocol: Protocol }) {
  const { t } = useTranslation();
  const { control, setValue } = useFormContext<TunnelRequest>();
  const encryption = useWatch({ control, name: 'settings.encryption' });
  const splash = useWatch({ control, name: 'settings.splash' });
  const fecData = useWatch({ control, name: 'settings.fecData' });
  const fecParity = useWatch({ control, name: 'settings.fecParity' });
  const covers = useWatch({ control, name: 'settings.coverPorts' }) ?? [];
  const backpackSetsUpOnly = protocol.id === 'l3:awg' || protocol.family === 'kernel';
  const reverse = protocol.id.startsWith('reverse:');
  const fec = fecData && fecParity ? `${fecData}+${fecParity}` : '';
  const splashWorks = protocol.splash && (protocol.tls || !!encryption);
  const presets = ['balance', 'turbo', 'aggressive'].concat(
    protocol.id === 'reverse:kcp' ? ['throughput'] : [],
  );
  const namesSite = ['l3:sni', 'l3:masque', 'reverse:xhttp'].includes(protocol.id);

  return (
    <Row gutter={12}>
      {!backpackSetsUpOnly && (
        <Col xs={24} md={12}>
          <FormField
            name="settings.preset"
            label={t('pages.tunnels.preset')}
            tooltip={t('pages.tunnels.presetHint')}
            transform={{ input: (v) => v || 'turbo' }}
          >
            <Select
              options={presets.map((p) => ({
                label: t(`pages.tunnels.presets.${p}`),
                value: p,
              }))}
            />
          </FormField>
        </Col>
      )}
      {protocol.encryptions && (
        <Col xs={24} md={12}>
          <FormField
            name="settings.encryption"
            label={t('pages.tunnels.encryption')}
            tooltip={t('pages.tunnels.encryptionHint')}
            transform={{ input: (v) => v ?? '' }}
            onAfterChange={(v) => {
              if (!v && !protocol.tls && splash) setValue('settings.splash', false);
            }}
          >
            <Select
              options={['', ...protocol.encryptions].map((e) => ({
                label: t(`pages.tunnels.encryptions.${e.replace('+', 'Plus') || 'none'}`),
                value: e,
              }))}
            />
          </FormField>
        </Col>
      )}
      {protocol.splash && (
        <Col xs={24} md={12}>
          <FormField
            name="settings.splash"
            label={t('pages.tunnels.splash')}
            tooltip={t('pages.tunnels.splashHint')}
            valueProp="checked"
          >
            <Switch disabled={!splashWorks} />
          </FormField>
        </Col>
      )}
      {protocol.stripe && (
        <Col xs={24} md={12}>
          <FormField
            name="settings.stripe"
            label={t('pages.tunnels.stripe')}
            tooltip={t('pages.tunnels.stripeHint')}
            transform={{ input: (v) => v || 0 }}
          >
            <Select
              options={[0, 2, 4, 8, 16, 32].map((n) => ({
                label: n === 0 ? t('pages.tunnels.off') : n,
                value: n,
              }))}
            />
          </FormField>
        </Col>
      )}
      {protocol.fec && (
        <Col xs={24} md={12}>
          <FormField
            name="settings.fecData"
            label={t('pages.tunnels.fec')}
            tooltip={t('pages.tunnels.fecHint')}
            transform={{
              input: () => fec,
              output: (v) => Number(String(v).split('+')[0]) || 0,
            }}
          >
            <Select
              onSelect={(v: string) =>
                setValue('settings.fecParity', Number(v.split('+')[1]) || 0, {
                  shouldDirty: true,
                })
              }
              options={[
                {
                  label: t(reverse ? 'pages.tunnels.fecEngine' : 'pages.tunnels.off'),
                  value: '',
                },
                ...[...new Set([...FEC_CHOICES, ...(fec ? [fec] : [])])].map((c) => ({
                  label: t('pages.tunnels.fecChoice', {
                    data: c.split('+')[0],
                    parity: c.split('+')[1],
                  }),
                  value: c,
                })),
              ]}
            />
          </FormField>
        </Col>
      )}
      {protocol.fec && !reverse && fec !== '' && (
        <Col xs={24} md={12}>
          <FormField
            name="settings.fecAuth"
            label={t('pages.tunnels.fecAuth')}
            tooltip={t('pages.tunnels.fecAuthHint')}
            valueProp="checked"
          >
            <Switch />
          </FormField>
        </Col>
      )}
      {namesSite && (
        <Col xs={24} md={12}>
          <FormField
            name="settings.sni"
            label={t('pages.tunnels.tlsName')}
            tooltip={t('pages.tunnels.tlsNameHint')}
          >
            <Input dir="ltr" placeholder={t('pages.tunnels.automatic')} />
          </FormField>
        </Col>
      )}
      {protocol.id === 'reverse:chameleon' && (
        <Col xs={24}>
          <Form.Item
            label={t('pages.tunnels.coverPorts')}
            tooltip={t('pages.tunnels.coverPortsHint')}
          >
            <Space wrap>
              <Switch
                aria-label={t('pages.tunnels.coverPorts')}
                checked={covers.length > 0}
                onChange={(on) =>
                  setValue('settings.coverPorts', on ? [2083, 2087, 8443] : [], {
                    shouldDirty: true,
                  })
                }
              />
              {covers.length > 0 &&
                COVERS.map((name, i) => (
                  <InputNumber
                    key={name}
                    aria-label={name}
                    prefix={<bdi dir="ltr">{name}</bdi>}
                    min={1}
                    max={65535}
                    value={covers[i]}
                    onChange={(v) =>
                      setValue(
                        'settings.coverPorts',
                        COVERS.map((_, j) => (j === i ? Number(v ?? 0) : (covers[j] ?? 0))),
                        { shouldDirty: true },
                      )
                    }
                  />
                ))}
            </Space>
          </Form.Item>
        </Col>
      )}
      {protocol.id === 'l3:spoof' && (
        <>
          <Col xs={24} md={12}>
            <FormField
              name="settings.spoof.profile"
              label={t('pages.tunnels.spoofProfile')}
              tooltip={t('pages.tunnels.spoofProfileHint')}
              transform={{ input: (v) => v || 'udp' }}
            >
              <Select options={SPOOF_PROFILES.map((p) => ({ label: p, value: p }))} />
            </FormField>
          </Col>
          <Col xs={24} md={12}>
            <FormField
              name="settings.spoof.stealth"
              label={t('pages.tunnels.spoofVary')}
              tooltip={t('pages.tunnels.spoofVaryHint')}
              valueProp="checked"
            >
              <Switch />
            </FormField>
          </Col>
          {(['sources', 'peerSources'] as const).map((field) => (
            <Col xs={24} md={12} key={field}>
              <FormField
                name={`settings.spoof.${field}`}
                label={t(`pages.tunnels.spoof_${field}`)}
                tooltip={t('pages.tunnels.spoofSourcesHint')}
                transform={{ input: (v) => v ?? [] }}
              >
                <Select
                  mode="tags"
                  open={false}
                  tokenSeparators={[',', ' ']}
                  suffixIcon={null}
                  tagRender={selectTagRender}
                />
              </FormField>
            </Col>
          ))}
        </>
      )}
    </Row>
  );
}
