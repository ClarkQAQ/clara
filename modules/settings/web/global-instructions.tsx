import { t } from '../../../web/src/shared/i18n'
import { useEffect, useId, useRef, useState } from 'react'
import { readResource, uploadResource } from '../../../web/src/shared/api/transfers'
import { checkHttpResponse } from '../../../web/src/shared/errors/errors'
import { useErrorReporter } from '../../../web/src/shared/errors/error-provider'
import { RoundedTextarea } from '../../../web/src/shared/ui/form-controls'
import { Dialog } from '../../../web/src/shared/ui/dialog'
import { usePersonalAgentName } from '@clara/personal-agent/web/personal-agent-name'
import { usePwaUpdateGuard } from '../../../web/src/app/pwa/pwa-context'
import { SettingRow, SettingsGroup } from '../../../web/src/shared/ui/forms/settings-components'
import '@clara/storage/web/assets/library-assets.css'

type MarkdownSettingsEditorProps = {
  resource: 'instructions' | 'resident_instructions' | 'project-instructions' | 'memory'
  project?: string
  title: string
  placeholder: string
  saveLabel?: string
  disabled?: boolean
  dialog?: boolean
  label?: string
  actionLabel?: string
}

export function MarkdownSettingsEditor({ resource, project, title, placeholder, saveLabel = t('common.save'), disabled, dialog = false, label = title, actionLabel = t('app.manage') }: MarkdownSettingsEditorProps) {
  const report = useErrorReporter()
  const id = useId()
  const textarea = useRef<HTMLTextAreaElement>(null)
  const [saved, setSaved] = useState<Awaited<ReturnType<typeof readResource>>>()
  const [draft, setDraft] = useState('')
  const [busy, setBusy] = useState(false)
  const [justSaved, setJustSaved] = useState(false)
  const [stale, setStale] = useState(false)
  const [loadFailed, setLoadFailed] = useState(false)
  const [loadAttempt, setLoadAttempt] = useState(0)
  const [open, setOpen] = useState(false)
  usePwaUpdateGuard({dirty: !!saved && draft !== saved.text, busy})

  const kind = resource === 'project-instructions' ? 'project_instructions' : resource
  const defaultText = saved?.defaultText

  useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    void readResource({kind, project}, signal).then(value => {
        if (!signal.aborted) {
          setSaved(value)
          edit(value.text)
          setStale(false)
        }
      }).catch(reason => {
        if (!signal.aborted) {
          setLoadFailed(true)
          report(reason)
        }
      })
    return () => controller.abort()
  }, [kind, loadAttempt, project, report])

  function edit(text: string) {
    setDraft(text)
    setJustSaved(false)
  }

  async function save() {
    if (busy || disabled || stale || !saved || draft === saved.text) return
    setBusy(true)
    setJustSaved(false)
    try {
      const response = await uploadResource({kind, project}, draft, {revision:saved.revision ?? undefined})
      if (response.status === 412) {
        setStale(true)
        return
      }
      await checkHttpResponse(response)
      setSaved({...saved, text:draft, revision:response.headers.get('ETag')})
      setJustSaved(true)
    } catch (reason) {
      report(reason)
    } finally {
      setBusy(false)
    }
  }

  function reload() {
    setSaved(undefined)
    setLoadFailed(false)
    setLoadAttempt(value => value + 1)
  }

  const editor = <>
    {saved === undefined ? loadFailed ? <button type="button" className="chip" onClick={reload}>{t('library.reload')}</button> :
      <p className="subtle" role="status">{t('settings.loading', { title })}</p> :
      <form className="work-form" onSubmit={event => { event.preventDefault(); void save() }}>
        <RoundedTextarea ref={textarea} aria-label={title} spellCheck={false}
          placeholder={placeholder} value={draft} readOnly={busy || disabled}
          onChange={event => edit(event.target.value)} />
        <div className="library-editor-actions">
          <span className="subtle" role="status">{stale ? t('settings.conflict') : justSaved ? t('settings.saved') : ''}</span>
          {stale ? <button type="button" className="chip" onClick={reload}>{t('settings.loadNew')}</button> :
            <div className="dialog-actions">
              {defaultText !== undefined && <button type="button" className="chip" disabled={busy || disabled || draft === defaultText}
                onClick={() => {
                  edit(defaultText)
                  textarea.current?.scrollTo(0, 0)
                }}>{t('settings.restoreDefaults')}</button>}
              <button type="submit" className="primary" disabled={busy || disabled || draft === saved.text}>{busy ? t('app.saving') : saveLabel}</button>
            </div>}
        </div>
      </form>}
  </>

  if (dialog) return <>
    <SettingRow label={label}>
      <button type="button" className="chip" aria-label={`${actionLabel} ${label}`} aria-haspopup="dialog"
        onClick={() => setOpen(true)}>{actionLabel}</button>
    </SettingRow>
    {open && <Dialog title={title} className="personalization-editor library-markdown-settings"
      close={() => {if (!busy) setOpen(false)}} closeDisabled={busy}>
      {editor}
    </Dialog>}
  </>

  return <section className="library-markdown-settings" aria-labelledby={id + '-title'}>
    <h2 id={id + '-title'}>{title}</h2>
    {editor}
  </section>
}

export function GlobalInstructions() {
  const personalAgentName = usePersonalAgentName()
  return <SettingsGroup title={t('settings.instructions')}>
    <MarkdownSettingsEditor resource="resident_instructions" title={t('settings.agentInstructions', { name: personalAgentName })} label={personalAgentName} actionLabel={t('common.edit')} dialog
      placeholder={t('settings.agentPrompt', { name: personalAgentName })} />
    <MarkdownSettingsEditor resource="instructions" title={t('settings.conversationInstructions')} label={t('settings.conversation')} actionLabel={t('common.edit')} dialog
      placeholder={t('settings.conversationPrompt')} />
  </SettingsGroup>
}

export function ImportantMemory() {
  return <SettingsGroup title={t('knowledge.memory')}>
    <MarkdownSettingsEditor resource="memory" title={t('settings.memoryFile')} label={t('settings.memory')} dialog
      placeholder={t('settings.memoryPrompt')} saveLabel={t('settings.saveMemory')} />
  </SettingsGroup>
}
