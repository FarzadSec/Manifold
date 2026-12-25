import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useQueryClient } from '@tanstack/react-query';
import { message } from 'antd';

import { HttpUtil } from '@/utils';
import { keys } from '@/api/queryKeys';
import { postJson, useAccess } from '@/api/queries/useAccess';
import type { TwoFactorSetupView } from '@/generated/types';
import TwoFactorModal from '@/pages/settings/TwoFactorModal';

// The signed-in account's own two-factor: its state, what switches it, and the dialogs that ask
// for the current password and a code. The caller renders the dialogs.
export function useTwoFactorSwitch() {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const [messageApi, messageContextHolder] = message.useMessage();
  const { me } = useAccess();
  const on = me?.twoFactorEnabled ?? false;
  const [setup, setSetup] = useState<TwoFactorSetupView | null>(null);
  const [turningOff, setTurningOff] = useState(false);

  async function toggle() {
    if (on) {
      setTurningOff(true);
      return;
    }
    const msg = await HttpUtil.get<TwoFactorSetupView>('/panel/api/access/me/twoFactor');
    if (msg.success && msg.obj) setSetup(msg.obj);
  }

  // A refusal keeps the dialog open, so a mistyped password can be corrected.
  async function save(body: Record<string, unknown>, done: string) {
    const msg = await postJson('/panel/api/access/me/twoFactor', body);
    if (!msg.success) return false;
    messageApi.success(done);
    void queryClient.invalidateQueries({ queryKey: keys.access.me() });
    return true;
  }

  const dialogs = (
    <>
      {messageContextHolder}
      <TwoFactorModal
        open={!!setup}
        title={t('pages.settings.security.twoFactorModalSetTitle')}
        token={setup?.secret ?? ''}
        type="set"
        askPassword
        onConfirm={(code, password) =>
          save(
            { enable: true, secret: setup?.secret, code, password },
            t('pages.settings.security.twoFactorModalSetSuccess'),
          )
        }
        onClose={() => setSetup(null)}
      />
      <TwoFactorModal
        open={turningOff}
        title={t('pages.settings.security.twoFactorModalDeleteTitle')}
        description={t('pages.settings.security.twoFactorModalRemoveStep')}
        type="confirm"
        askPassword
        onConfirm={(code, password) =>
          save(
            { enable: false, code, password },
            t('pages.settings.security.twoFactorModalDeleteSuccess'),
          )
        }
        onClose={() => setTurningOff(false)}
      />
    </>
  );
  return { on, toggle, dialogs };
}
