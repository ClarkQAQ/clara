import { Code, ConnectError } from '@connectrpc/connect'
import { useId, useState, type FormEvent } from 'react'
import { usePwaUpdateGuard } from '../../../app/pwa/pwa-context'
import { NostrAdmission } from '../../../rpc/cloud/v1/runtime_settings_pb'
import { api } from '../../../shared/api/api'
import { refreshLimits } from '../../../shared/api/limits'
import { errorMessage } from '../../../shared/errors/errors'
import { ConfirmAction } from '../../../shared/ui/dialog'
import { Switch } from '../../../shared/ui/form-controls'
import { PanelStatus, usePanel } from '../../../shared/ui/forms/panels'
import { SettingRow, SettingsGroup } from '../../../shared/ui/forms/settings-components'
import { ByteSizeInput, DurationInput, IntegerSetting } from './admin-settings-inputs'
import { durationNanoseconds } from './admin-settings-values'
import { RuntimeLimits } from './runtime-limits'
import { completeSettings, readSettings, runtimePatch, type RuntimeFieldProps, type RuntimePatch, type RuntimeSection } from './runtime-settings'
import './admin-runtime-settings.css'

const nostrAdmissions = [
  [NostrAdmission.OFF, '关闭校验'],
  [NostrAdmission.CUSTODIED, '公钥已托管'],
  [NostrAdmission.PHONE_VERIFIED, '公钥已托管且手机号已验证'],
] as const

type RuntimePage = {section: RuntimeSection; title: string}

export function AdminRuntimeSettings(props: RuntimePage) {
  const panel = usePanel(readSettings)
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

  async function save(patch: RuntimePatch) {
    setBusy('save')
    setFeedback(undefined)
    try {
      const response = await api.updateRuntimeSettings({revision: settings.revision, group: {case: 'patch', value: patch}})
      const saved = completeSettings(response.settings)
      setSettings(saved)
      void refreshLimits().catch(() => {})
      setReset(previous => previous + 1)
      setDirty(false)
      setFeedback({message: '已保存'})
    } catch (reason) {
      if (ConnectError.from(reason).code === Code.Aborted) setConflict(true)
      else setFeedback({message: errorMessage(reason), error: true})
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
      setFeedback({message: errorMessage(reason), error: true})
    } finally {
      setBusy(undefined)
    }
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy || conflict) return
    setFeedback(undefined)
    try {
      const patch = runtimePatch(section, new FormData(event.currentTarget))
      const previous = durationNanoseconds(settings.storage.trashRetention)
      const next = patch.storage && durationNanoseconds(patch.storage.trashRetention)
      if (previous !== undefined && next !== undefined && next < previous) {
        setConfirmation(patch)
        return
      }
      void save(patch)
    } catch (reason) {
      setFeedback({message: errorMessage(reason), error: true})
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
        {conflict && <p className="error" role="alert">系统配置已被其他操作更新。重新读取会舍弃当前编辑。</p>}
        {feedback && <p className={feedback.error ? 'error' : 'subtle'} role={feedback.error ? 'alert' : 'status'}>{feedback.message}</p>}
      </div>
      {conflict && <button type="button" className="chip" disabled={Boolean(busy)} onClick={() => void reload()}>
        {busy === 'reload' ? '正在读取…' : '重新读取'}
      </button>}
      <button className="primary" type="submit" disabled={Boolean(busy) || conflict}>
        {busy === 'save' ? '正在保存…' : '保存'}
      </button>
    </div>

    {confirmation && <ConfirmAction close={() => setConfirmation(undefined)} action={{
      title: '缩短回收站保留时长',
      description: '回收站内超过新时限的知识空间和 Wiki 页面将提前过期并被清理。此后移入回收站的文件将按新时限保留。',
      label: '确认保存', danger: true, run: () => save(confirmation),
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
    <SettingsGroup title="账号" variant="card">
      <SettingRow label="开放密码注册" controlId={registrationId}>
        <Switch id={registrationId} label="开放密码注册" visuallyHiddenLabel name="registration" defaultChecked={account.registration} />
      </SettingRow>
      <SettingRow label="启用 SSH 连接" controlId={sshEnabledId}>
        <Switch id={sshEnabledId} label="启用 SSH 连接" visuallyHiddenLabel name="sshEnabled" defaultChecked={account.sshEnabled} />
      </SettingRow>
      {(settings.nostrAuthzenConfigured || nostrAdmission !== NostrAdmission.OFF) && <SettingRow
        label="Nostr 准入" controlId={nostrAdmissionId} className="runtime-setting-field"
        description={settings.nostrAuthzenConfigured ? undefined : 'AuthZEN 网关未配置'}>
        <select id={nostrAdmissionId} name="nostrAdmission" defaultValue={nostrAdmission}>
          {nostrAdmissions.map(([value, label]) => <option key={value} value={value}
            disabled={!settings.nostrAuthzenConfigured && value !== NostrAdmission.OFF && value !== nostrAdmission}>{label}</option>)}
        </select>
      </SettingRow>}
    </SettingsGroup>

    <SettingsGroup title="Agent" variant="card">
      <IntegerSetting name="maxConcurrentTurns" label="部署并发轮数" value={agent.maxConcurrentTurns} positive />
      <IntegerSetting name="quotaConcurrentTurns" label="账号并发轮数" value={agent.quotaConcurrentTurns} unlimited />
      <SettingRow label="个人 Agent 心跳" controlId={tickEnabledId}>
        <Switch id={tickEnabledId} label="个人 Agent 心跳" visuallyHiddenLabel name="tickEnabled" defaultChecked={agent.tickEnabled} />
      </SettingRow>
      <SettingRow label="心跳间隔" className="runtime-setting-field">
        <DurationInput name="tickInterval" label="心跳间隔" value={agent.tickInterval} />
      </SettingRow>
    </SettingsGroup>

    <SettingsGroup title="文件与存储" variant="card">
      <SettingRow label="单文件上限" className="runtime-setting-field">
        <ByteSizeInput name="maxFileBytes" label="单文件上限" value={storage.maxFileBytes} minimum={1n} />
      </SettingRow>
      <SettingRow label="回收站保留时长" className="runtime-setting-field">
        <DurationInput name="trashRetention" label="回收站保留时长" value={storage.trashRetention} />
      </SettingRow>
    </SettingsGroup>
  </fieldset>
}
