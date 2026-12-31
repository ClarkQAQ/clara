import { t } from '../../../../web/src/shared/i18n'
import { NostrAdmission, type RuntimeSettings } from '../../../../web/src/rpc/cloud/v1/runtime_settings_pb'
import { api } from '../../../../web/src/shared/api/api'
import { DisplayError } from '../../../../web/src/shared/errors/errors'
import { field } from '../../../../web/src/shared/ui/forms/form-data'
import { byteSizeSetting, durationSetting, settingInteger } from './admin-settings-values'
import { limitPatch } from './runtime-limits'

const millisecond = 1000000n

export function completeSettings(settings?: RuntimeSettings) {
  if (!settings?.account || !settings.agent?.tickInterval || settings.agent.tickEnabled === undefined || !settings.storage) {
    throw new DisplayError(() => t('admin.settings.incomplete'))
  }
  return {
    revision: settings.revision, account: settings.account,
    agent: {...settings.agent, tickInterval: settings.agent.tickInterval},
    storage: settings.storage,
    limitOverrides: settings.limitOverrides, effectiveLimits: settings.effectiveLimits, defaultLimits: settings.defaultLimits,
    nostrAuthzenConfigured: settings.nostrAuthzenConfigured,
  }
}

export async function readSettings(signal?: AbortSignal) {
  const response = await api.getRuntimeSettings({}, {signal})
  return completeSettings(response.settings)
}

export type RuntimePatch = ReturnType<typeof runtimePatch>
export type RuntimeSection = 'settings' | 'limits'
export type RuntimeFieldProps = {settings: ReturnType<typeof completeSettings>; disabled: boolean}

export function runtimePatch(section: RuntimeSection, form: FormData, settings: ReturnType<typeof completeSettings>) {
  if (section === 'limits') return {
    limitOverrides: limitPatch(form),
    agent: {
      maxConcurrentTurns: settingInteger(field(form, 'maxConcurrentTurns'), t('admin.settings.concurrentTotal'), 1n),
      quotaConcurrentTurns: settingInteger(field(form, 'quotaConcurrentTurns'), t('admin.settings.concurrentAccount'), 0n),
    },
    storage: {
      maxFileBytes: byteSizeSetting(form, 'maxFileBytes', t('admin.settings.fileLimit'), 1n),
      trashRetention: settings.storage.trashRetention,
    },
  }
  return {
    account: {
      registration: form.has('registration'),
      sshEnabled: form.has('sshEnabled'),
      nostrAdmission: form.has('nostrAdmission') ? Number(field(form, 'nostrAdmission')) as NostrAdmission : undefined,
    },
    agent: {
      maxConcurrentTurns: settings.agent.maxConcurrentTurns,
      quotaConcurrentTurns: settings.agent.quotaConcurrentTurns,
      tickEnabled: form.has('tickEnabled'),
      tickInterval: durationSetting(form, 'tickInterval', t('admin.settings.interval'), millisecond),
    },
    storage: {
      maxFileBytes: settings.storage.maxFileBytes,
      trashRetention: durationSetting(form, 'trashRetention', t('admin.settings.trash'), millisecond),
    },
  }
}
