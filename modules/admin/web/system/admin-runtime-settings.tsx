import { usePageChange } from '../../../../web/src/shared/api/page-events'
import { t } from '../../../../web/src/shared/i18n'
import { Code, ConnectError } from '@connectrpc/connect'
import { useEffect, useId, useState, type FormEvent } from 'react'
import { usePwaUpdateGuard } from '../../../../web/src/app/pwa/pwa-context'
import { NostrAdmission } from '../../../../web/src/rpc/cloud/v1/runtime_settings_pb'
import { api } from '../../../../web/src/shared/api/api'
import { refreshLimits } from '../../../../web/src/shared/api/limits'
import { applyWebTimeouts } from '../../../../web/src/shared/api/timeouts'
import { errorMessage } from '../../../../web/src/shared/errors/errors'
import { ConfirmAction } from '../../../../web/src/shared/ui/dialog'
import { Switch } from '../../../../web/src/shared/ui/form-controls'
import { PanelStatus, usePanel } from '../../../../web/src/shared/ui/forms/panels'
import { SettingRow, SettingsGroup } from '../../../../web/src/shared/ui/forms/settings-components'
import { DurationInput } from './admin-settings-inputs'
import { durationNanoseconds } from './admin-settings-values'
import { RuntimeLimits } from './runtime-limits'
import { completeSettings, readSettings, runtimePatch, type RuntimeFieldProps, type RuntimePatch, type RuntimeSection } from './runtime-settings'
import './admin-runtime-settings.css'

const nostrAdmissions = () => [
  [NostrAdmission.OFF, t('admin.settings.verificationOff')],
  [NostrAdmission.CUSTODIED, t('admin.settings.managedKey')],
  [NostrAdmission.PHONE_VERIFIED, t('admin.settings.verifiedPhone')],
] as const

type RuntimePage = {section: RuntimeSection; title: string}

export function AdminRuntimeSettings(props: RuntimePage) {
  const panel = usePanel(readSettings)
  usePageChange('config', () => void panel.refresh(true))
  return <>
    <PanelStatus busy={panel.busy} error={panel.error} refresh={() => void panel.refresh()} />
    {panel.data && <RuntimeEditor {...props} initial={panel.data} />}
  </>
}

type Feedback = {message: string; error?: boolean}

function RuntimeEditor({section, title, initial}: RuntimePage & {initial: ReturnType<typeof completeSettings>}) {
  const [settings, setSettings] = useState(initial)
  const [reset, setReset] = useState(0)
  const [busy, setBusy] = useState<'save' | 'reload'>()
  const [dirty, setDirty] = useState(false)
  const [feedback, setFeedback] = useState<Feedback>()
  const [conflict, setConflict] = useState(false)
  const [confirmation, setConfirmation] = useState<RuntimePatch>()
  const Fields = section === 'limits' ? RuntimeLimits : RuntimeFields
  usePwaUpdateGuard({dirty, busy: !!busy})

  useEffect(() => {
    if (busy || initial.revision <= settings.revision) return
    if (dirty) setConflict(true)
    else {
      setSettings(initial)
      setReset(value => value + 1)
    }
  }, [initial, busy, dirty, settings.revision])

  async function save(patch: RuntimePatch) {
    setBusy('save')
    setFeedback(undefined)
    try {
      const response = await api.updateRuntimeSettings({revision: settings.revision, group: {case: 'patch', value: patch}})
      const saved = completeSettings(response.settings)
      setSettings(saved)
      const {http_timeout, upload_idle_timeout} = saved.effectiveLimits
      if (http_timeout !== undefined) applyWebTimeouts({
        http_timeout: http_timeout / 1_000_000n,
        upload_idle_timeout: ((upload_idle_timeout ?? http_timeout) + 999_999n) / 1_000_000n,
      })
      void refreshLimits().catch(() => {})
      setReset(previous => previous + 1)
      setDirty(false)
      setFeedback({get message() { return t('admin.settings.saved') }})
    } catch (reason) {
      if (ConnectError.from(reason).code === Code.Aborted) setConflict(true)
      else setFeedback({get message() { return errorMessage(reason) }, error: true})
    } finally {
      setBusy(undefined)
    }
  }

  async function reload() {
    setBusy('reload')
    setFeedback(undefined)
    try {
      const fresh = await readSettings()
      setSettings(fresh)
      setReset(previous => previous + 1)
      setDirty(false)
      setConflict(false)
    } catch (reason) {
      setFeedback({get message() { return errorMessage(reason) }, error: true})
    } finally {
      setBusy(undefined)
    }
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy || conflict) return
    setFeedback(undefined)
    try {
      const patch = runtimePatch(section, new FormData(event.currentTarget), settings)
      const previous = durationNanoseconds(settings.storage.trashRetention)
      const next = patch.storage && durationNanoseconds(patch.storage.trashRetention)
      if (previous !== undefined && next !== undefined && next < previous) {
        setConfirmation(patch)
        return
      }
      void save(patch)
    } catch (reason) {
      setFeedback({get message() { return errorMessage(reason) }, error: true})
    }
  }

  function edited() {
    setDirty(true)
    if (feedback && !feedback.error) setFeedback(undefined)
  }

  return <form className="admin-runtime-settings" aria-label={title} onSubmit={submit} onChange={edited}>
    <Fields key={reset} settings={settings} disabled={Boolean(busy)} />

    <div className="runtime-actions">
      <div className="runtime-feedback">
        {conflict && <p className="error" role="alert">{t('admin.settings.conflict')}</p>}
        {feedback && <p className={feedback.error ? 'error' : 'subtle'} role={feedback.error ? 'alert' : 'status'}>{feedback.message}</p>}
      </div>
      {conflict && <button type="button" className="chip" disabled={Boolean(busy)} onClick={() => void reload()}>
        {busy === 'reload' ? t('common.loading') : t('admin.settings.reload')}
      </button>}
      <button className="primary" type="submit" disabled={Boolean(busy) || conflict}>
        {busy === 'save' ? t('common.saving') : t('common.save')}
      </button>
    </div>

    {confirmation && <ConfirmAction close={() => setConfirmation(undefined)} action={{
      title: t('admin.settings.shorten'),
      description: t('admin.settings.retentionNotice'),
      label: t('admin.settings.confirmSave'), danger: true, run: () => save(confirmation),
    }} />}
  </form>
}

function RuntimeFields({settings, disabled}: RuntimeFieldProps) {
  const registrationId = useId()
  const sshEnabledId = useId()
  const nostrAdmissionId = useId()
  const tickEnabledId = useId()
  const {account, agent, storage} = settings
  const nostrAdmission = account.nostrAdmission ?? NostrAdmission.OFF
  return <fieldset className="runtime-groups" disabled={disabled}>
    <SettingsGroup title={t('admin.account')} variant="card">
      <SettingRow label={t('admin.settings.registration')} controlId={registrationId}>
        <Switch id={registrationId} label={t('admin.settings.registration')} visuallyHiddenLabel name="registration" defaultChecked={account.registration} />
      </SettingRow>
      <SettingRow label={t('admin.settings.ssh')} controlId={sshEnabledId}>
        <Switch id={sshEnabledId} label={t('admin.settings.ssh')} visuallyHiddenLabel name="sshEnabled" defaultChecked={account.sshEnabled} />
      </SettingRow>
      {(settings.nostrAuthzenConfigured || nostrAdmission !== NostrAdmission.OFF) && <SettingRow
        label={t('admin.settings.nostr')} controlId={nostrAdmissionId} className="runtime-setting-field"
        description={settings.nostrAuthzenConfigured ? undefined : t('admin.settings.gatewayMissing')}>
        <select id={nostrAdmissionId} name="nostrAdmission" defaultValue={nostrAdmission}>
          {nostrAdmissions().map(([value, label]) => <option key={value} value={value}
            disabled={!settings.nostrAuthzenConfigured && value !== NostrAdmission.OFF && value !== nostrAdmission}>{label}</option>)}
        </select>
      </SettingRow>}
    </SettingsGroup>

    <SettingsGroup title="Agent" variant="card">
      <SettingRow label={t('admin.settings.heartbeat')} controlId={tickEnabledId}>
        <Switch id={tickEnabledId} label={t('admin.settings.heartbeat')} visuallyHiddenLabel name="tickEnabled" defaultChecked={agent.tickEnabled} />
      </SettingRow>
      <SettingRow label={t('admin.settings.interval')} className="runtime-setting-field">
        <DurationInput name="tickInterval" label={t('admin.settings.interval')} value={agent.tickInterval} />
      </SettingRow>
    </SettingsGroup>

    <SettingsGroup title={t('admin.settings.storage')} variant="card">
      <SettingRow label={t('admin.settings.trash')} className="runtime-setting-field">
        <DurationInput name="trashRetention" label={t('admin.settings.trash')} value={storage.trashRetention} />
      </SettingRow>
    </SettingsGroup>
  </fieldset>
}
