import { useRef, useState, type FormEvent } from 'react'
import type { Automation } from '../../rpc/cloud/v1/integrations_pb'
import { useErrorReporter } from '../../shared/errors/error-provider'
import { errorMessage, isFormError } from '../../shared/errors/errors'
import { Dialog } from '../../shared/ui/dialog'
import { RoundedTextarea } from '../../shared/ui/form-controls'
import { field } from '../../shared/ui/forms/form-data'
import { SettingsDisclosure } from '../../shared/ui/forms/settings-components'
import { triggerLabels, type AutomationDraft, type AutomationInput, type TriggerKind } from './use-automations'

export function AutomationEditor({ draft, item, close, save, toggle, toggling }: {
  draft: AutomationDraft; item?: Automation; close: () => void; save: (automation: AutomationInput, imapPassword?: string) => Promise<void>;
  toggle: (item: Automation) => Promise<void>; toggling: boolean;
}) {
  const report = useErrorReporter()
  const [kind, setKind] = useState<TriggerKind>(draft.trigger?.case ?? 'cron')
  const imap = draft.trigger?.case === 'imap' ? draft.trigger.value : undefined
  const [host, setHost] = useState(imap?.host ?? '')
  const [port, setPort] = useState(String(imap?.port || 993))
  const [username, setUsername] = useState(imap?.username ?? '')
  const [error, setError] = useState('')
  const [saving, setSaving] = useState(false)
  const pending = useRef(false)
  const passwordRequired = !imap?.hasPassword || host.trim().toLowerCase() !== imap.host ||
    Number(port) !== imap.port || username.trim() !== imap.username

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending.current || toggling) return
    const data = new FormData(event.currentTarget)
    const automation: AutomationInput = {
      id: draft.id, title: field(data, 'title'), prompt: field(data, 'prompt'), enabled: item?.enabled ?? draft.enabled ?? true,
    }
    switch (kind) {
      case 'cron':
        automation.trigger = { case: 'cron', value: { expression: field(data, 'expression') } }
        break
      case 'inbox':
        automation.trigger = { case: 'inbox', value: {} }
        break
      case 'imap':
        automation.trigger = { case: 'imap', value: {
          host: host.trim(), port: Number(port), username: username.trim(), mailbox: field(data, 'mailbox'),
        } }
        break
    }
    pending.current = true
    setError('')
    setSaving(true)
    try {
      await save(automation, kind === 'imap' ? String(data.get('password') ?? '') : undefined)
      close()
    } catch (reason) {
      if (isFormError(reason)) setError(errorMessage(reason))
      else report(reason)
    } finally {
      pending.current = false
      setSaving(false)
    }
  }

  return <Dialog title={draft.id ? '编辑任务' : '新建任务'} className="automation-editor" close={close} closeDisabled={saving}>
    <form className="automation-editor-form" onSubmit={event => void submit(event)}>
      <div className="automation-editor-scroll">
        <fieldset className="work-form panel-edit" disabled={saving}>
          <div className="automation-editor-groups">
            <div className="automation-editor-fields">
              <label>名称<input name="title" required defaultValue={draft.title} /></label>
              <label>任务内容<RoundedTextarea name="prompt" required defaultValue={draft.prompt} rows={4} /></label>
            </div>
            <div className="automation-editor-group">
              {draft.id ? <div className="automation-editor-kind"><span>触发方式</span><span>{triggerLabels[kind]}</span></div>
                : <label><span>触发方式</span><select aria-label="触发方式" value={kind} onChange={event => setKind(event.target.value as TriggerKind)}>
                  {Object.entries(triggerLabels).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
                </select></label>}
              {kind === 'cron' && <label><span>Cron 表达式（默认 UTC）</span><input name="expression" required maxLength={120}
                defaultValue={draft.trigger?.case === 'cron' ? draft.trigger.value.expression : draft.expression} placeholder="0 9 * * 1-5" /></label>}
              {kind === 'imap' && <>
                <label><span>IMAP 主机</span><input name="host" required value={host} onChange={event => setHost(event.target.value)} placeholder="imap.example.com" /></label>
                <label><span>账号</span><input name="username" autoComplete="off" required value={username} onChange={event => setUsername(event.target.value)} /></label>
                <label><span>{passwordRequired ? '应用密码' : '应用密码（可选）'}</span>
                  <input type="password" name="password" required={passwordRequired} autoComplete="new-password"
                    placeholder="密码或应用专用密码" /></label>
              </>}
            </div>
            {kind === 'imap' && <SettingsDisclosure title="高级" className="automation-advanced">
              <div className="automation-editor-group">
                <label><span>端口</span><input name="port" type="number" min={1} max={65535} required value={port}
                  onChange={event => setPort(event.target.value)} onInvalid={event => {
                    const details = event.currentTarget.closest('details')
                    if (details) details.open = true
                  }} /></label>
                <label><span>邮箱文件夹</span><input name="mailbox" defaultValue={imap?.mailbox || 'INBOX'} /></label>
              </div>
            </SettingsDisclosure>}
          </div>
          {error && <p className="error" role="alert">{error}</p>}
        </fieldset>
      </div>
      <div className="dialog-actions automation-editor-actions">
        {item && <button type="button" className="chip" disabled={saving || toggling}
          onClick={() => void toggle(item)}>{item.enabled ? '暂停' : '继续'}</button>}
        <button className="primary" disabled={saving || toggling}>{saving ? '正在保存…' : '保存任务'}</button>
      </div>
    </form>
  </Dialog>
}
