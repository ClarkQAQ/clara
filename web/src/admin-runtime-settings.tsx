import { Code, ConnectError } from '@connectrpc/connect'
import { useId, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { api } from './api'
import { BillingSettingsFields } from './admin-billing-settings'
import { ConfirmAction } from './dialog'
import { DisplayError, errorMessage } from './errors'
import { RoundedTextarea, Switch } from './form-controls'
import { PlusIcon, TrashIcon } from './openai-icons'
import { field, PanelStatus, usePanel } from './panels'
import type { RuntimeSettings, RuntimeSpeechSettings } from './rpc/clara/v1/runtime_settings_pb'
import { ByteSizeInput, DurationInput } from './admin-settings-inputs'
import { billingSettingsInput, byteSizeSetting, durationNanoseconds, durationSetting, settingInteger } from './admin-settings-values'
import './admin-runtime-settings.css'

const millisecond = 1000000n

function completeSettings(settings?: RuntimeSettings) {
  if (!settings?.account || !settings.agent || !settings.storage || !settings.speech) {
    throw new DisplayError('运行设置响应不完整')
  }
  return {
    revision: settings.revision, account: settings.account, agent: settings.agent,
    storage: settings.storage, speech: settings.speech, speechConfigured: settings.speechConfigured,
    billing: settings.billing ?? {currency: '', tiers: []},
  }
}

async function readSettings(signal?: AbortSignal) {
  const response = await api.getRuntimeSettings({}, {signal})
  return completeSettings(response.settings)
}

export function AdminRuntimeSettings() {
  const panel = usePanel(readSettings)
  return <>
    <PanelStatus {...panel} />
    {panel.data && <RuntimeEditor initial={panel.data} />}
  </>
}

type Feedback = {message: string; error?: boolean}
type RuntimePatch = ReturnType<typeof runtimePatch>

function RuntimeEditor({initial}: {initial: Awaited<ReturnType<typeof readSettings>>}) {
  const [settings, setSettings] = useState(initial)
  const [reset, setReset] = useState(0)
  const [busy, setBusy] = useState<'save' | 'reload'>()
  const [feedback, setFeedback] = useState<Feedback>()
  const [conflict, setConflict] = useState(false)
  const [confirmation, setConfirmation] = useState<RuntimePatch>()

  async function save(patch: RuntimePatch) {
    setBusy('save')
    setFeedback(undefined)
    try {
      const response = await api.updateRuntimeSettings({revision: settings.revision, group: {case: 'patch', value: patch}})
      setSettings(completeSettings(response.settings))
      setReset(previous => previous + 1)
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
      setSettings(await readSettings())
      setReset(previous => previous + 1)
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
      const patch = runtimePatch(new FormData(event.currentTarget), settings.billing.currency)
      const previous = durationNanoseconds(settings.storage.trashRetention)
      const next = durationNanoseconds(patch.storage.trashRetention)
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
    if (feedback && !feedback.error) setFeedback(undefined)
  }

  const {account, agent, storage, speech, billing} = settings
  return <form className="admin-runtime-settings" aria-label="运行设置" onSubmit={submit} onChange={edited}>
    <fieldset className="runtime-groups" key={reset} disabled={Boolean(busy)}>
      <RuntimeSection title="账号">
        <div className="setting-row runtime-setting-field">
          <span>开放密码注册</span>
          <Switch label="开放密码注册" visuallyHiddenLabel name="registration" defaultChecked={account.registration} />
        </div>
        <div className="setting-row runtime-setting-field">
          <span>新会话有效期</span>
          <DurationInput name="sessionTtl" label="新会话有效期" value={account.sessionTtl} />
        </div>
      </RuntimeSection>

      <RuntimeSection title="Agent 并发与配额">
        <IntegerSetting name="maxConcurrentTurns" label="部署并发轮数" value={agent.maxConcurrentTurns} positive />
        <IntegerSetting name="quotaConcurrentTurns" label="账号并发轮数" value={agent.quotaConcurrentTurns} unlimited />
        <IntegerSetting name="quotaTokensPerMonth" label="账号每月令牌配额" value={agent.quotaTokensPerMonth} unlimited />
      </RuntimeSection>

      <RuntimeSection title="订阅档位">
        <BillingSettingsFields settings={billing} edited={edited} />
      </RuntimeSection>

      <RuntimeSection title="文件与存储">
        <div className="setting-row runtime-setting-field">
          <span>单文件上限</span>
          <ByteSizeInput name="maxFileBytes" label="单文件上限" value={storage.maxFileBytes} minimum={1n} />
        </div>
        <div className="setting-row runtime-setting-field">
          <span>账号存储配额<small>不限填 0</small></span>
          <ByteSizeInput name="quotaStorageBytes" label="账号存储配额" value={storage.quotaStorageBytes} />
        </div>
        <div className="setting-row runtime-setting-field">
          <span>回收站保留时长</span>
          <DurationInput name="trashRetention" label="回收站保留时长" value={storage.trashRetention} />
        </div>
      </RuntimeSection>

      <RuntimeSection title="语音输出">
        {!settings.speechConfigured && <p role="status" className="subtle runtime-speech-status">语音服务未配置</p>}
        <SpeechFields settings={speech} edited={edited} />
      </RuntimeSection>
    </fieldset>

    <div className="runtime-actions">
      <div className="runtime-feedback">
        {conflict && <p className="error" role="alert">运行设置已被其他操作更新。重新读取会舍弃当前编辑。</p>}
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

function RuntimeSection({title, children}: {title: string; children: ReactNode}) {
  const heading = useId()
  return <section aria-labelledby={heading}>
    <h2 id={heading}>{title}</h2>
    <div className="setting-group">{children}</div>
  </section>
}

function IntegerSetting({name, label, value, positive, signed, unlimited}: {
  name: string; label: string; value: bigint; positive?: boolean; signed?: boolean; unlimited?: boolean
}) {
  return <label className="setting-row runtime-setting-field">
    <span>{label}{unlimited && <small>不限填 0</small>}</span>
    <input name={name} type="number" inputMode={signed ? undefined : 'numeric'} step="1"
      min={signed ? undefined : positive ? 1 : 0} required defaultValue={String(value)} />
  </label>
}

function runtimePatch(form: FormData, currency: string) {
  return {
    account: {
      registration: form.has('registration'),
      sessionTtl: durationSetting(form, 'sessionTtl', '新会话有效期', millisecond),
    },
    agent: {
      maxConcurrentTurns: settingInteger(field(form, 'maxConcurrentTurns'), '部署并发轮数', 1n),
      quotaConcurrentTurns: settingInteger(field(form, 'quotaConcurrentTurns'), '账号并发轮数', 0n),
      quotaTokensPerMonth: settingInteger(field(form, 'quotaTokensPerMonth'), '账号每月令牌配额', 0n),
    },
    storage: {
      maxFileBytes: byteSizeSetting(form, 'maxFileBytes', '单文件上限', 1n),
      quotaStorageBytes: byteSizeSetting(form, 'quotaStorageBytes', '账号存储配额'),
      trashRetention: durationSetting(form, 'trashRetention', '回收站保留时长', millisecond),
    },
    speech: speechValues(form),
    billing: billingSettingsInput(form, currency),
  }
}

function speechValues(form: FormData) {
  const aliases = form.getAll('voiceAlias')
  const ids = form.getAll('voiceId')
  const voices = aliases.map((alias, index) => ({alias: String(alias).trim(), id: String(ids[index]).trim()}))
  const seenAliases = new Set<string>()
  for (const [index, {alias, id}] of voices.entries()) {
    if (!/^[\p{L}\p{N}\p{M}_-]{1,64}$/u.test(alias) || !/^[a-zA-Z0-9_-]{1,64}$/.test(id)) {
      throw new DisplayError(`第 ${index + 1} 个音色的别名或 ID 格式无效`)
    }
    if (seenAliases.has(alias)) throw new DisplayError(`音色别名「${alias}」重复`)
    seenAliases.add(alias)
  }
  const cfgScale = Number(field(form, 'cfgScale'))
  if (!Number.isFinite(cfgScale) || cfgScale < 0) throw new DisplayError('引导强度须为非负有限数值')
  return {
    voices, defaultVoice: voices[Number(field(form, 'defaultVoice'))]?.alias ?? '',
    instruction: field(form, 'instruction'), cfgScale,
    seed: settingInteger(field(form, 'seed'), '采样种子', -9223372036854775808n),
    requestTimeout: durationSetting(form, 'requestTimeout', '请求超时'),
    maxAudioBytes: byteSizeSetting(form, 'maxAudioBytes', '单段音频上限'),
  }
}

function SpeechFields({settings, edited}: {settings: RuntimeSpeechSettings; edited: () => void}) {
  const [voices, setVoices] = useState(() => settings.voices.map((voice, key) => ({alias: voice.alias, id: voice.id, key})))
  const [defaultKey, setDefaultKey] = useState(() => voices.find(voice => voice.alias === settings.defaultVoice)?.key)
  const nextKey = useRef(voices.length)
  const defaultIndex = Math.max(0, voices.findIndex(voice => voice.key === defaultKey))

  function rename(key: number, alias: string) {
    setVoices(current => current.map(voice => voice.key === key ? {...voice, alias} : voice))
  }

  return <>
    <div className="runtime-voices">
      <div className="runtime-voices-heading">
        <h3>音色</h3>
        <button type="button" className="chip" onClick={() => {
          const key = nextKey.current++
          setVoices(current => [...current, {alias: '', id: '', key}])
          edited()
        }}><PlusIcon />添加音色</button>
      </div>
      {voices.map((voice, index) => <div className="runtime-voice-row" key={voice.key}>
        <label>别名<input name="voiceAlias" required value={voice.alias} onChange={event => rename(voice.key, event.target.value)} /></label>
        <label>音色 ID<input name="voiceId" required defaultValue={voice.id} /></label>
        <button type="button" className="icon" aria-label={`移除音色 ${voice.alias || index + 1}`}
          onClick={() => {
            setVoices(current => current.filter(item => item.key !== voice.key))
            edited()
          }}><TrashIcon /></button>
      </div>)}
    </div>
    {voices.length > 0 && <label className="setting-row runtime-setting-field">
      <span>默认音色</span>
      <select name="defaultVoice" value={defaultIndex} onChange={event => setDefaultKey(voices[Number(event.target.value)].key)}>
        {voices.map((voice, index) => <option key={voice.key} value={index}>{voice.alias || `音色 ${index + 1}`}</option>)}
      </select>
    </label>}
    <label className="setting-row runtime-setting-field">
      <span>朗读指令</span><RoundedTextarea name="instruction" rows={2} defaultValue={settings.instruction} />
    </label>
    <label className="setting-row runtime-setting-field">
      <span>引导强度（CFG）</span><input name="cfgScale" type="number" step="any" min="0" required defaultValue={settings.cfgScale} />
    </label>
    <IntegerSetting name="seed" label="采样种子" value={settings.seed} signed />
    <div className="setting-row runtime-setting-field">
      <span>请求超时</span>
      <DurationInput name="requestTimeout" label="请求超时" value={settings.requestTimeout} />
    </div>
    <div className="setting-row runtime-setting-field">
      <span>单段音频上限<small>不限填 0</small></span>
      <ByteSizeInput name="maxAudioBytes" label="单段音频上限" value={settings.maxAudioBytes} />
    </div>
  </>
}
