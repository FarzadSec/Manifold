import { useTranslation } from 'react-i18next';
import { Alert, Form, Input, Typography } from 'antd';
import { useFormContext } from 'react-hook-form';

import { FormField, rhfZodValidate } from '@/components/form/rhf';
import StoreCertPicker from '@/pages/certs/StoreCertPicker';
import { BrowserServerSchema } from '@/schemas/protocols/inbound/browser';

export default function BrowserFields() {
  const { t } = useTranslation();
  const { setValue, getValues } = useFormContext();
  const set = (field: 'domain' | 'certificateFile' | 'keyFile', value: string) =>
    setValue(`settings.server.${field}`, value, { shouldDirty: true, shouldValidate: true });

  return (
    <>
      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 16 }}
        title={t('pages.inbounds.browser.intro')}
      />
      <Form.Item label=" ">
        <StoreCertPicker
          empty={
            <Typography.Text type="secondary">
              {t('pages.inbounds.browser.certMissing')}
            </Typography.Text>
          }
          onPick={(certFile, keyFile, domains) => {
            set('certificateFile', certFile);
            set('keyFile', keyFile);
            // A wildcard names no address of its own, so the admin types the one in use.
            const name = domains.find((d) => !d.startsWith('*'));
            if (name && !getValues('settings.server.domain')) set('domain', name);
          }}
        />
      </Form.Item>
      <FormField
        name={['settings', 'server', 'domain']}
        label={t('pages.inbounds.browser.domain')}
        tooltip={t('pages.inbounds.browser.domainHint')}
        rules={{ validate: rhfZodValidate(BrowserServerSchema.shape.domain) }}
      >
        <Input placeholder="de.example.com" autoComplete="off" spellCheck={false} />
      </FormField>
      <FormField
        name={['settings', 'server', 'certificateFile']}
        label={t('pages.inbounds.publicKey')}
        rules={{ validate: rhfZodValidate(BrowserServerSchema.shape.certificateFile) }}
      >
        <Input autoComplete="off" spellCheck={false} />
      </FormField>
      <FormField
        name={['settings', 'server', 'keyFile']}
        label={t('pages.inbounds.privatekey')}
        rules={{ validate: rhfZodValidate(BrowserServerSchema.shape.keyFile) }}
      >
        <Input autoComplete="off" spellCheck={false} />
      </FormField>
    </>
  );
}
