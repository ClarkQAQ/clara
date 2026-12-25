import { useEffect, useRef, useState, type FormEvent } from 'react'
import { api } from '../../../shared/api/api'
import { t } from '../../../shared/i18n'
import { errorMessage } from '../../../shared/errors/errors'
import { Dialog } from '../../../shared/ui/dialog'
import { RoundedTextarea } from '../../../shared/ui/form-controls'
import { libraryJSON, mutation, notifyLibraryChanged } from '../../library/library-nodes'

export type WorkflowSource = { title: string; messageId: string; result: string }

export function WorkflowDraft({source, close}: {source: WorkflowSource; close: () => void}) {
  const [scheduled, setScheduled] = useState(false)
  const [draftId] = useState(() => crypto.randomUUID())
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const pending = useRef(false)
  const title = useRef<HTMLInputElement>(null)
  const [prompt, setPrompt] = useState<string>()
  useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    api.getWorkflowInputs({messageId: source.messageId}, {signal}).then(({inputs}) => {
      if (!signal.aborted) setPrompt(inputs.join('\n\n'))
    }).catch(reason => {
      if (!signal.aborted) setError(errorMessage(reason))
    })
    return () => controller.abort()
  }, [source.messageId])
  const initial = prompt ? prompt + '\n\n' + t('chat.workflow.example') + '\n' + source.result : source.result

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending.current || prompt === undefined) return
    const data = new FormData(event.currentTarget)
    const field = (key: string) => String(data.get(key) ?? '').trim()
    pending.current = true
    setError('')
    setSaving(true)
    try {
      if (scheduled) {
        await api.putAutomation({draftId, automation: {
          title: field('name'), prompt: field('body'), enabled: false,
          trigger: {case: 'cron', value: {expression: field('expression')}},
        }})
      } else {
        await libraryJSON('skill', {parentId: 'root'}, mutation('POST', {
          draftId, name: field('name'), description: field('description'), body: field('body'),
        }))
        notifyLibraryChanged()
      }
      close()
    } catch (reason) {
      setError(errorMessage(reason))
    } finally {
      pending.current = false
      setSaving(false)
    }
  }

  return <Dialog title={t('chat.workflow.save')} close={close} initialFocus={title} closeDisabled={saving}>
    <form className="work-form" onSubmit={save}>
      <label>{t('chat.workflow.type')}
        <select disabled={saving || prompt === undefined} value={scheduled ? 'cron' : 'skill'} onChange={event => {
          setScheduled(event.target.value === 'cron')
          setError('')
        }}>
          <option value="skill">{t('knowledge.skill')}</option>
          <option value="cron">{t('chat.workflow.schedule')}</option>
        </select>
      </label>
      <label>{t('common.name')}<input ref={title} readOnly={saving} required name="name" defaultValue={source.title} /></label>
      <div hidden={scheduled}><label>{t('chat.workflow.description')}
        <input readOnly={saving} name="description" defaultValue={source.title} />
      </label></div>
      <div hidden={!scheduled}><label>{t('automations.cron')}
        <input readOnly={saving} required={scheduled} name="expression" placeholder="0 9 * * 1" />
      </label></div>
      {prompt === undefined
        ? !error && <p role="status">{t('common.loading')}</p>
        : <label>{t('chat.workflow.instructions')}<RoundedTextarea readOnly={saving} name="body" required rows={7} defaultValue={initial} /></label>}
      {error && <p role="alert" className="error">{error}</p>}
      <div className="dialog-actions">
        <button type="button" className="chip" disabled={saving} onClick={close}>{t('common.cancel')}</button>
        <button className="primary" disabled={saving || prompt === undefined}>{saving ? t('common.saving') : scheduled ? t('chat.workflow.savePaused') : t('common.save')}</button>
      </div>
    </form>
  </Dialog>
}
