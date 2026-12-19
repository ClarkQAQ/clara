import { useId, useRef, useState, type FormEvent } from 'react'
import { Dialog } from '../../../shared/ui/dialog'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { RoundedTextarea } from '../../../shared/ui/form-controls'
import { knowledgeApi } from '../knowledge-api'
import { WikiTagInput } from '../../documents/document-header'
import { wikiTagsWithInput } from '../../documents/document-metadata'
import { validateWikiTags } from './knowledge-page-metadata'
import type { KnowledgePage } from '../../../rpc/cloud/v1/knowledge_spaces_pb'

export function PageForm({spaceId,existing,revision,close,saved}: {
  spaceId: string; existing?: KnowledgePage; revision?:bigint;
  close: () => void; saved: (page: KnowledgePage) => void
}) {
  const report = useErrorReporter()
  const [title,setTitle] = useState(existing?.title ?? '')
  const [description,setDescription] = useState(existing?.description ?? '')
  const [tags,setTags] = useState(existing?.tags ?? [])
  const [metadataRevision] = useState(existing?.metadataRevision)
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
      const meta = {spaceId,title:title.trim(),description:description.trim(),tags:pageTags}
      const page = existing ? await knowledgeApi.updatePage({...meta,pageId:existing.id,baseRevision:revision,baseMetadataRevision:metadataRevision}) : await knowledgeApi.createPage(meta)
      saved(page)
    } catch (reason) {report(reason)} finally {setBusy(false)}
  }

  return <Dialog title={existing ? '页面设置' : '新建页面'} close={close} closeDisabled={busy}>
    <form className="work-form" onSubmit={event => void submit(event)}>
      <label>页面名称<input value={title} required autoFocus maxLength={160} disabled={busy} onChange={event => setTitle(event.target.value)} /></label>
      <label>页面摘要<RoundedTextarea value={description} rows={3} maxLength={1000} disabled={busy} onChange={event => setDescription(event.target.value)} /></label>
      <div className="wiki-tag-field">
        <label htmlFor={tagId}>标签</label>
        <WikiTagInput id={tagId} ref={tagInput} value={tagText} tags={tags} disabled={busy} placeholder="输入标签后按回车"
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
        <button type="button" className="chip" disabled={busy} onClick={close}>取消</button>
        <button className="primary" disabled={busy || !title.trim()}>{busy ? '正在保存…' : existing ? '保存设置' : '创建页面'}</button>
      </div>
    </form>
  </Dialog>
}
