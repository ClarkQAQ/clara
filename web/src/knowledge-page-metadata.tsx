import { useCallback, useEffect, useLayoutEffect, useRef, useState, type ChangeEvent, type ComponentPropsWithRef, type CompositionEvent, type FocusEvent, type FormEvent, type KeyboardEvent } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { errorMessage } from './errors'
import { knowledgeApi } from './knowledge-api'
import { refreshKnowledgeDirectory } from './knowledge-data'
import { CloseIcon } from './openai-icons'
import type { KnowledgePage } from './rpc/cloud/v1/knowledge_spaces_pb'
import './knowledge-page-metadata.css'

type Field = 'title' | 'description' | 'tags'
type Metadata = Pick<KnowledgePage, 'title' | 'description' | 'tags'>
type Draft = {
  field: Field
  base: Metadata
  text: string
  tags: string[]
}
type EditTarget = {field: Field; focus: () => void}
type SaveError = {message: string; retry?: boolean}

const labels: Record<Field, string> = {title:'标题', description:'描述', tags:'标签'}
const encoder = new TextEncoder()

export function wikiTagsWithInput(tags: string[], input: string) {
  const tag = input.trim()
  return tag && !tags.includes(tag) ? [...tags, tag] : tags
}

function equalTags(left: string[], right: string[]) {
  return left.length === right.length && left.every((tag, index) => tag === right[index])
}

function fieldChanged(field: Field, first: Metadata, second: Metadata) {
  return field === 'tags' ? !equalTags(first.tags, second.tags) : first[field] !== second[field]
}

function changes(draft: Draft): Metadata {
  const {title, description, tags} = draft.base
  if (draft.field === 'tags') return {title, description, tags:wikiTagsWithInput(draft.tags, draft.text)}
  return {title, description, tags, [draft.field]:draft.text.trim()}
}

export function validateWikiTags(tags: string[]) {
  if (tags.length > 20) return '最多可添加 20 个标签'
  if (tags.some(tag => encoder.encode(tag).length > 120 || /\p{Cc}/u.test(tag))) return '标签过长或包含无效字符'
  return ''
}

function validate(draft: Draft, value: Metadata) {
  if (draft.field === 'tags') return validateWikiTags(value.tags)
  if (draft.field === 'title') {
    if (!value.title) return '请输入页面标题'
    if (encoder.encode(value.title).length > 600 || /\p{Cc}/u.test(value.title)) return '标题过长或包含无效字符'
  } else if (encoder.encode(value.description).length > 4000 || value.description.includes('\0')) {
    return '描述过长或包含无效字符'
  }
  return ''
}

export function usePageMetadata({page, writable, revision, update, accessError}: {
  page?: KnowledgePage
  writable: boolean
  revision?: bigint
  update: (page: KnowledgePage) => void
  accessError: (reason: unknown) => void
}) {
  const [draft, setDraft] = useState<Draft>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<SaveError>()
  const [conflict, setConflict] = useState<Metadata>()
  const request = useRef<AbortController>(null)
  const activeDraft = useRef<Draft>(undefined)
  const activeTarget = useRef<EditTarget>(null)
  const queuedTarget = useRef<EditTarget>(null)
  const input = useRef<HTMLInputElement | HTMLTextAreaElement>(null)
  const composing = useRef(false)
  const commitAfterComposition = useRef(false)
  const returnFocus = useRef<() => void>(null)
  const dirty = !!draft && fieldChanged(draft.field, draft.base, changes(draft))
  const inputRef = useCallback((node: HTMLInputElement | HTMLTextAreaElement | null) => {input.current = node}, [])

  useEffect(() => () => request.current?.abort(), [])
  useLayoutEffect(() => {
    if (draft || !returnFocus.current) return
    returnFocus.current()
    returnFocus.current = null
  }, [draft])

  function writeDraft(next?: Draft) {
    activeDraft.current = next
    setDraft(next)
  }

  function open(snapshot: Metadata, target: EditTarget) {
    const {field} = target
    activeTarget.current = target
    writeDraft({field, base:snapshot, text:field === 'tags' ? '' : snapshot[field], tags:snapshot.tags})
    setError(undefined)
    setConflict(undefined)
  }

  function focusInput() {
    input.current?.focus({preventScroll:true})
  }

  function start(field: Field, focus: () => void) {
    if (!writable || !page) return
    const target = {field, focus}
    const current = activeDraft.current
    if (!current) {
      open(page, target)
    } else if (current.field === field && !request.current) {
      focusInput()
    } else {
      queuedTarget.current = target
      if (!request.current) void save(false)
    }
  }

  function finish(snapshot: Metadata, restoreFocus: boolean) {
    const next = queuedTarget.current
    queuedTarget.current = null
    if (next) {
      if (activeDraft.current?.field === next.field) focusInput()
      open(snapshot, next)
      return
    }
    if (restoreFocus && input.current?.form?.contains(document.activeElement)) {
      returnFocus.current = activeTarget.current?.focus ?? null
    }
    commitAfterComposition.current = false
    composing.current = false
    activeTarget.current = null
    writeDraft(undefined)
    setError(undefined)
    setConflict(undefined)
  }

  function cancel() {
    if (request.current || !page) return
    queuedTarget.current = null
    finish(page, true)
  }

  function change(text: string) {
    const current = activeDraft.current
    if (!current || request.current) return
    writeDraft({...current, text:current.field === 'title' ? text.replace(/\r\n?|\n/g, ' ') : text})
    setError(undefined)
  }

  function addTag() {
    const current = activeDraft.current
    if (current?.field !== 'tags' || !current.text.trim() || request.current) return
    const tags = wikiTagsWithInput(current.tags, current.text)
    const validation = validateWikiTags(tags)
    if (validation) {
      setError({message:validation})
      return
    }
    writeDraft({...current, tags, text:''})
    setError(undefined)
  }

  function removeTag(tag: string) {
    const current = activeDraft.current
    if (current?.field !== 'tags' || request.current) return
    focusInput()
    writeDraft({...current, tags:current.tags.filter(item => item !== tag)})
    setError(undefined)
  }

  function compose(active: boolean, text?: string) {
    composing.current = active
    if (active) return
    if (text !== undefined) change(text)
    if (commitAfterComposition.current) {
      commitAfterComposition.current = false
      void save(false)
    }
  }

  function isComposing() {
    return composing.current
  }

  function stopTransfer() {
    if (!queuedTarget.current) return
    queuedTarget.current = null
    focusInput()
  }

  async function save(restoreFocus: boolean, acceptConflict = false) {
    const current = activeDraft.current
    if (!current || !page || !writable || request.current) return
    if (composing.current) {
      commitAfterComposition.current = true
      return
    }
    if (conflict && !acceptConflict) {
      stopTransfer()
      return
    }
    const submitted = acceptConflict && conflict ? {...current, base:conflict} : current
    if (submitted !== current) {
      writeDraft(submitted)
      setConflict(undefined)
    }
    const value = changes(submitted)
    if (!fieldChanged(submitted.field, submitted.base, value)) {
      finish(page, restoreFocus)
      return
    }
    const validation = validate(submitted, value)
    if (validation) {
      setError({message:validation})
      stopTransfer()
      return
    }
    const controller = new AbortController()
    const {signal} = controller
    request.current = controller
    setBusy(true)
    setError(undefined)
    const key = {spaceId:page.spaceId, pageId:page.id}
    let snapshot = page
    let baseRevision = revision ?? page.revision
    try {
      for (let attempt = 0; attempt < 2; attempt++) {
        if (!fieldChanged(submitted.field, value, snapshot)) {
          finish(snapshot, restoreFocus)
          refreshKnowledgeDirectory()
          return
        }
        if (fieldChanged(submitted.field, submitted.base, snapshot)) {
          setConflict(snapshot)
          stopTransfer()
          return
        }
        const {title, description, tags, metadataRevision} = snapshot
        try {
          const updated = await knowledgeApi.updatePage({
            ...key, title, description, tags, baseRevision, baseMetadataRevision:metadataRevision,
            [submitted.field]:value[submitted.field],
          }, {signal})
          if (signal.aborted) return
          update(updated)
          finish(updated, restoreFocus)
          refreshKnowledgeDirectory()
          return
        } catch (reason) {
          if (signal.aborted) return
          if (attempt > 0 || ConnectError.from(reason).code !== Code.Aborted) throw reason
          snapshot = await knowledgeApi.getPage(key, {signal})
          if (signal.aborted) return
          update(snapshot)
          baseRevision = snapshot.revision
        }
      }
    } catch (reason) {
      if (signal.aborted) return
      const code = ConnectError.from(reason).code
      if ([Code.NotFound, Code.PermissionDenied, Code.Unauthenticated].includes(code)) accessError(reason)
      setError({message:code === Code.Aborted ? '页面仍在更新，请再次保存' : errorMessage(reason) || '保存失败，请重试', retry:true})
      stopTransfer()
    } finally {
      if (!signal.aborted) setBusy(false)
      request.current = null
    }
  }

  return {draft, busy, dirty, error, conflict, inputRef, start, cancel, change, addTag, removeTag, compose, isComposing, save}
}

type Editor = ReturnType<typeof usePageMetadata>

export function WikiTagInput({tags, removeTag, tagListLabel = '待保存的页面标签', ...input}: ComponentPropsWithRef<'input'> & {
  tags: string[]; removeTag: (tag: string) => void; tagListLabel?: string
}) {
  return <div className="wiki-metadata-tags">
    {!!tags.length && <ul className="wiki-tags" aria-label={tagListLabel}>{tags.map((tag, index) => <li key={`${index}:${tag}`}>
      <span>{tag}</span><button type="button" className="wiki-tag-remove" aria-label={'移除标签 ' + tag}
        disabled={input.disabled || input.readOnly} onClick={() => removeTag(tag)}><CloseIcon /></button>
    </li>)}</ul>}
    <div className="wiki-tag-entry"><input autoComplete="off" {...input} /></div>
  </div>
}

function MetadataForm({editor}: {editor: Editor}) {
  const {draft, busy, conflict, error, inputRef} = editor
  const attachInput = useCallback((node: HTMLInputElement | HTMLTextAreaElement | null) => {
    inputRef(node)
    if (node) {
      const end = node.value.length
      node.setSelectionRange(end, end)
    }
  }, [inputRef])
  if (!draft) return null
  const {field, text, tags} = draft
  const label = labels[field]
  const input = {
    'aria-label':'页面' + label,
    ref:attachInput,
    autoFocus:true,
    readOnly:busy,
    value:text,
    onChange:(event: ChangeEvent<HTMLInputElement | HTMLTextAreaElement>) => editor.change(event.target.value),
    onCompositionStart:() => editor.compose(true),
    onCompositionEnd:(event: CompositionEvent<HTMLInputElement | HTMLTextAreaElement>) => editor.compose(false, event.currentTarget.value),
  }
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    void editor.save(true)
  }
  function blur(event: FocusEvent<HTMLFormElement>) {
    const next = event.relatedTarget
    if (next instanceof Node && event.currentTarget.contains(next)) return
    void editor.save(false)
  }
  function keyDown(event: KeyboardEvent<HTMLFormElement>) {
    if (editor.isComposing() || event.nativeEvent.isComposing || event.key === 'Process' || event.keyCode === 229 || busy) return
    if (event.key === 'Escape') {
      event.preventDefault()
      editor.cancel()
      return
    }
    if (event.key !== 'Enter') return
    if (field === 'tags' && event.target instanceof HTMLInputElement) {
      event.preventDefault()
      editor.addTag()
    } else if (event.target instanceof HTMLTextAreaElement && (field === 'title' || event.metaKey || event.ctrlKey)) {
      event.preventDefault()
      void editor.save(true)
    }
  }
  return <form className="wiki-metadata-form" data-field={field} onSubmit={submit} onKeyDown={keyDown} onBlur={blur} aria-label={'编辑页面' + label}>
    {field === 'title' && <textarea {...input} rows={1} />}
    {field === 'description' && <textarea {...input} className="wiki-metadata-value" rows={1} placeholder="添加描述" />}
    {field === 'tags' && <WikiTagInput {...input} tags={tags} removeTag={editor.removeTag} aria-label="新标签" placeholder="添加标签" />}
    {error && <div className="wiki-metadata-status">
      <p className="wiki-metadata-error" role="alert">{error.message}</p>
      {error.retry && <button type="submit" className="chip" disabled={busy}>重试</button>}
    </div>}
    {conflict && <div className="wiki-metadata-status wiki-metadata-conflict">
      <p role="alert">此{label}已更新。当前值为「{(field === 'tags' ? conflict.tags.join('、') : conflict[field]) || '空'}」。</p>
      <div className="wiki-metadata-conflict-actions">
        <button type="button" className="chip" onClick={editor.cancel}>使用当前值</button>
        <button type="button" className="chip" onClick={() => void editor.save(true, true)}>使用我的修改</button>
      </div>
    </div>}
  </form>
}

export function WikiPageMetadata({page, writable, editor}: {
  page: KnowledgePage
  writable: boolean
  editor: Editor
}) {
  const title = useRef<HTMLButtonElement>(null)
  const description = useRef<HTMLButtonElement>(null)
  const tags = useRef<HTMLDivElement>(null)
  const field = writable ? editor.draft?.field : undefined
  function editTags(index = 0) {
    editor.start('tags', () => {
      const buttons = tags.current?.querySelectorAll('button')
      const trigger = buttons?.[index] ?? buttons?.[0]
      trigger?.focus()
    })
  }
  return <>
    {field === 'title' ? <MetadataForm editor={editor} /> : <h1>{writable ?
      <button ref={title} type="button" className="wiki-metadata-title" title="编辑页面标题"
        onClick={() => editor.start('title', () => title.current?.focus())}>{page.title}</button> : page.title}
    </h1>}
    {(writable || page.description || page.tags.length > 0) && <div className="wiki-page-metadata">
      {field === 'description' ? <MetadataForm editor={editor} /> : writable ?
        <button ref={description} type="button" className={page.description ? 'wiki-metadata-value' : 'wiki-metadata-value wiki-metadata-placeholder'}
          title="编辑页面描述" onClick={() => editor.start('description', () => description.current?.focus())}>
          {page.description || '添加描述'}
        </button> : page.description && <div className="wiki-metadata-value">{page.description}</div>}
      {field === 'tags' ? <MetadataForm editor={editor} /> : (page.tags.length > 0 || writable) && <div ref={tags} className="wiki-metadata-tags">
        {page.tags.length > 0 ? <ul className="wiki-tags" aria-label="页面标签">{page.tags.map((tag, index) => <li key={tag}>
          {writable ? <button type="button" className="wiki-tag-trigger" title="编辑页面标签" aria-label={'编辑页面标签 ' + tag}
            onClick={() => editTags(index)}>{tag}</button> : <span>{tag}</span>}
        </li>)}</ul> : <button type="button" className="wiki-metadata-value wiki-metadata-placeholder"
          onClick={() => editTags()}>添加标签</button>}
      </div>}
    </div>}
  </>
}
