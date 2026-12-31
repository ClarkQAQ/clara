import { t } from '../../../../web/src/shared/i18n'
import { useId, useRef, useState, type FormEvent } from 'react'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { RoundedTextarea } from '../../../../web/src/shared/ui/form-controls'
import { knowledgeApi } from '../knowledge-api'
import { WikiTagInput } from '@clara/documents/web/document-header'
import { wikiTagsWithInput } from '@clara/documents/web/document-metadata'
import { validateWikiTags } from './knowledge-page-metadata'
import type { KnowledgePage } from '../../../../web/src/rpc/cloud/v1/pages_pb'

export function PageForm({parentId,close,saved}: {
  parentId: string
  close: () => void; saved: (page: KnowledgePage) => void
}) {
  const report = useErrorReporter()
  const [title,setTitle] = useState('')
  const [description,setDescription] = useState('')
  const [tags,setTags] = useState<string[]>([])
  const [tagText,setTagText] = useState('')
  const [tagError,setTagError] = useState('')
  const [busy,setBusy] = useState(false)
  const tagId = useId()
  const tagInput = useRef<HTMLInputElement>(null)
  const composingTag = useRef(false)

  function collectTags() {
    const values = wikiTagsWithInput(tags, tagText)
    const error = validateWikiTags(values)
    setTagError(error)
    if (error) return undefined
    setTags(values)
    setTagText('')
    return values
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!title.trim() || busy || composingTag.current) return
    const pageTags = collectTags()
    if (!pageTags) {
      tagInput.current?.focus()
      return
    }
    setBusy(true)
    try {
      const meta = {parentId,title:title.trim(),description:description.trim(),tags:pageTags}
      const page = await knowledgeApi.createPage(meta)
      saved(page)
    } catch (reason) {report(reason)} finally {setBusy(false)}
  }

  return <Dialog title={t('knowledge.newPage')} close={close} closeDisabled={busy}>
    <form className="work-form" onSubmit={event => void submit(event)}>
      <label>{t('knowledge.pageName')}<input value={title} required autoFocus maxLength={160} disabled={busy} onChange={event => setTitle(event.target.value)} /></label>
      <label>{t('knowledge.summary')}<RoundedTextarea value={description} rows={3} maxLength={1000} disabled={busy} onChange={event => setDescription(event.target.value)} /></label>
      <div className="wiki-tag-field">
        <label htmlFor={tagId}>{t('documents.tags')}</label>
        <WikiTagInput id={tagId} ref={tagInput} value={tagText} tags={tags} disabled={busy} placeholder={t('knowledge.addTag')}
          aria-invalid={!!tagError} aria-describedby={tagError ? `${tagId}-error` : undefined}
          removeTag={tag => {
            tagInput.current?.focus()
            setTags(previous => previous.filter(value => value !== tag))
            setTagError('')
          }} onChange={event => {
            setTagText(event.target.value)
            setTagError('')
          }} onCompositionStart={() => {composingTag.current = true}}
          onCompositionEnd={() => {composingTag.current = false}} onKeyDown={event => {
            if (event.key !== 'Enter' || composingTag.current || event.nativeEvent.isComposing || event.keyCode === 229) return
            event.preventDefault()
            collectTags()
          }} />
        {tagError && <p id={`${tagId}-error`} className="wiki-metadata-error" role="alert">{tagError}</p>}
      </div>
      <div className="dialog-actions">
        <button type="button" className="chip" disabled={busy} onClick={close}>{t('common.cancel')}</button>
        <button className="primary" disabled={busy || !title.trim()}>{busy ? t('common.saving') : t('knowledge.createPage')}</button>
      </div>
    </form>
  </Dialog>
}
