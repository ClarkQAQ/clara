import { t } from '../../../web/src/shared/i18n'
import { useRef, useState, type FormEvent } from 'react'
import type { Automation } from '../../../web/src/rpc/cloud/v1/integrations_pb'
import { useErrorReporter } from '../../../web/src/shared/errors/error-provider'
import { errorMessage, isFormError } from '../../../web/src/shared/errors/errors'
import { Dialog } from '../../../web/src/shared/ui/dialog'
import { RoundedTextarea } from '../../../web/src/shared/ui/form-controls'
import { field } from '../../../web/src/shared/ui/forms/form-data'
import { SettingsDisclosure } from '../../../web/src/shared/ui/forms/settings-components'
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
  const [failure, setFailure] = useState<{ reason: unknown }>()
  const error = failure ? errorMessage(failure.reason) : ''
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
    setFailure(undefined)
    setSaving(true)
    try {
      await save(automation, kind === 'imap' ? String(data.get('password') ?? '') : undefined)
      close()
    } catch (reason) {
      if (isFormError(reason)) setFailure({ reason })
      else report(reason)
    } finally {
      pending.current = false
      setSaving(false)
    }
  }

  return <Dialog title={draft.id ? t('automations.edit') : t('automations.create')} className="automation-editor" close={close} closeDisabled={saving}>
    <form className="automation-editor-form" onSubmit={event => void submit(event)}>
      <div className="automation-editor-scroll">
        <fieldset className="work-form panel-edit" disabled={saving}>
          <div className="automation-editor-groups">
            <div className="automation-editor-fields">
              <label>{t('common.name')}<input name="title" required defaultValue={draft.title} /></label>
              <label>{t('automations.prompt')}<RoundedTextarea name="prompt" required defaultValue={draft.prompt} rows={4} /></label>
            </div>
            <div className="automation-editor-group">
              {draft.id ? <div className="automation-editor-kind"><span>{t('automations.trigger')}</span><span>{t(triggerLabels[kind])}</span></div>
                : <label><span>{t('automations.trigger')}</span><select aria-label={t('automations.trigger')} value={kind} onChange={event => setKind(event.target.value as TriggerKind)}>
                  {Object.entries(triggerLabels).map(([value, label]) => <option key={value} value={value}>{t(label)}</option>)}
                </select></label>}
              {kind === 'cron' && <label><span>{t('automations.cron')}</span><input name="expression" required maxLength={120}
                defaultValue={draft.trigger?.case === 'cron' ? draft.trigger.value.expression : draft.expression} placeholder="0 9 * * 1-5" /></label>}
              {kind === 'imap' && <>
                <label><span>{t('automations.imap.host')}</span><input name="host" required value={host} onChange={event => setHost(event.target.value)} placeholder="imap.example.com" /></label>
                <label><span>{t('automations.imap.account')}</span><input name="username" autoComplete="off" required value={username} onChange={event => setUsername(event.target.value)} /></label>
                <label><span>{passwordRequired ? t('automations.imap.appPassword') : t('automations.imap.optionalPassword')}</span>
                  <input type="password" name="password" required={passwordRequired} autoComplete="new-password"
                    placeholder={t('automations.imap.password')} /></label>
              </>}
            </div>
            {kind === 'imap' && <SettingsDisclosure title={t('automations.advanced')} className="automation-advanced">
              <div className="automation-editor-group">
                <label><span>{t('automations.imap.port')}</span><input name="port" type="number" min={1} max={65535} required value={port}
                  onChange={event => setPort(event.target.value)} onInvalid={event => {
                    const details = event.currentTarget.closest('details')
                    if (details) details.open = true
                  }} /></label>
                <label><span>{t('automations.imap.folder')}</span><input name="mailbox" defaultValue={imap?.mailbox || 'INBOX'} /></label>
              </div>
            </SettingsDisclosure>}
          </div>
          {error && <p className="error" role="alert">{error}</p>}
        </fieldset>
      </div>
      <div className="dialog-actions automation-editor-actions">
        {item && <button type="button" className="chip" disabled={saving || toggling}
          onClick={() => void toggle(item)}>{item.enabled ? t('common.pause') : t('common.resume')}</button>}
        <button className="primary" disabled={saving || toggling}>{saving ? t('common.saving') : t('automations.save')}</button>
      </div>
    </form>
  </Dialog>
}
