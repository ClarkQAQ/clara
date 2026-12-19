import { lazy, Suspense, useEffect, useId, useRef, useState, type FormEvent, type Ref } from 'react'
import { createPortal } from 'react-dom'
import { libraryRequest } from '../../../shared/api/transfers'
import { Dialog } from '../../../shared/ui/dialog'
import { checkHttpResponse, DisplayError, errorMessage } from '../../../shared/errors/errors'
import { DocumentHeader } from '../../documents/document-header'
import { mutation, notifyLibraryChanged, type LibraryNode } from '../library-nodes'
import { usePwaUpdateGuard } from '../../../app/pwa/pwa-context'
import './memory-editor.css'

const MarkdownEditor = lazy(() => import('../../documents/editor/markdown-editor'))

type MemoryFields = {title: string; description: string; tags: string[]; markdown: string}
type MemoryDocument = MemoryFields & {entry: LibraryNode; revision: string}
type BodyDraft = () => string

const emptyMemory: MemoryFields = {title: '', description: '', tags: [], markdown: ''}

class MemoryConflict extends DisplayError {}

function validMemoryLabel(value: string, limit: number) {
  return [...value].length <= limit && !value.includes('\0')
}

async function requestMemory(id: string, options?: RequestInit): Promise<MemoryDocument> {
  const response = await libraryRequest('memory/entry', id ? {id} : {}, options)
  if (options?.method === 'PUT' && (response.status === 412 || response.status === 409)) {
    throw new MemoryConflict('记忆已在其他位置更新。')
  }
  checkHttpResponse(response, '无法读取或保存记忆')
  const revision = response.headers.get('ETag')
  if (!revision) throw new DisplayError('未能读取记忆版本，请重试')
  const memory = await response.json() as Omit<MemoryDocument, 'revision'>
  return {...memory, tags: memory.tags ?? [], revision}
}

function MemoryForm({toolbar, initial, save, reload, actions, close, titleInput, busy, setBusy, dirtyChanged, readOnly = false}: {
  toolbar: HTMLElement | null
  initial?: MemoryDocument
  save: (values: MemoryFields, revision?: string) => Promise<MemoryDocument>
  reload?: () => Promise<MemoryDocument>
  actions?: HTMLSpanElement | null
  close?: () => void
  titleInput?: Ref<HTMLTextAreaElement>
  busy: boolean
  setBusy: (busy: boolean) => void
  dirtyChanged: (dirty: boolean) => void
  readOnly?: boolean
}) {
  const formId = useId()
  const [base, setBase] = useState<MemoryFields>(initial ?? emptyMemory)
  const [revision, setRevision] = useState(initial?.revision)
  const [draft, setDraft] = useState(base)
  const [bodyDraft, setBodyDraft] = useState<BodyDraft>()
  const [bodySession, setBodySession] = useState(0)
  const [issue, setIssue] = useState('')
  const [conflict, setConflict] = useState(false)
  const [status, setStatus] = useState('')
  const pending = useRef(false)
  const {tags} = draft
  const tagsChanged = tags.length !== base.tags.length || tags.some((tag, index) => tag !== base.tags[index])
  const tagIssue = !tagsChanged ? '' : tags.length > 20 ? '最多可添加 20 个标签' :
    tags.some(tag => !tag.trim() || !validMemoryLabel(tag, 80)) ? '标签不能为空，也不能超过 80 个字符' : ''
  const dirty = draft.title !== base.title || draft.description !== base.description ||
    bodyDraft !== undefined || tagsChanged

  useEffect(() => {dirtyChanged(dirty)}, [dirty, dirtyChanged])
  useEffect(() => () => dirtyChanged(false), [dirtyChanged])

  function begin() {
    pending.current = true
    setBusy(true)
    setIssue('')
    setStatus('')
  }

  function end() {
    pending.current = false
    setBusy(false)
  }

  function reset(memory: MemoryDocument) {
    setBase(memory)
    setRevision(memory.revision)
    setDraft(memory)
    setBodyDraft(undefined)
    setBodySession(value => value + 1)
    setConflict(false)
    dirtyChanged(false)
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const title = draft.title.trim()
    if (pending.current || conflict || tagIssue || readOnly || !title || !dirty) return
    if (title !== base.title.trim() && !validMemoryLabel(title, 200)) {
      setIssue('标题最多可输入 200 个字符')
      return
    }
    if (draft.description !== base.description && !validMemoryLabel(draft.description, 600)) {
      setIssue('描述最多可输入 600 个字符')
      return
    }
    begin()
    try {
      const markdown = bodyDraft?.() ?? draft.markdown
      const saved = await save({title: draft.title, description: draft.description, tags, markdown}, revision)
      reset(saved)
      setStatus('已保存')
    } catch (reason) {
      setIssue(errorMessage(reason))
      if (reason instanceof MemoryConflict) setConflict(true)
    } finally {
      end()
    }
  }

  async function loadLatest() {
    if (!reload || pending.current || !window.confirm('放弃草稿并载入最新版本？')) return
    begin()
    try {
      reset(await reload())
    } catch (reason) {
      setIssue(errorMessage(reason))
    } finally {
      end()
    }
  }

  const saveButton = <button type="submit" form={formId} className="primary"
    disabled={busy || conflict || !!tagIssue || !draft.title.trim() || !dirty}>
    {busy ? '正在保存…' : initial ? '保存' : '创建记忆'}
  </button>

  return <div className="memory-form">
    <form id={formId} onSubmit={event => void submit(event)}>
      <DocumentHeader key={bodySession} value={draft} titleInput={titleInput} readOnly={readOnly} disabled={busy}
        tagError={tagIssue} onChange={next => {
          setDraft(current => ({...current,...next}))
          setStatus('')
          if (!conflict) setIssue('')
        }} />
      {issue && <p className="wiki-metadata-error" role="alert">{issue}</p>}
      {conflict && <button type="button" className="chip memory-reload" disabled={busy}
        onClick={() => void loadLatest()}>载入最新版本</button>}
      {status && <p role="status" className="subtle memory-status">{status}</p>}
    </form>
    <div inert={busy}>
      <Suspense fallback={<p role="status">正在打开编辑器…</p>}>
        <MarkdownEditor key={bodySession} toolbar={toolbar} editable={!readOnly} file={{source:base.markdown, label:'记忆正文',
          change:(write,dirty) => {setBodyDraft(() => dirty ? write : undefined); setStatus('')}}} />
      </Suspense>
    </div>
    {close && <div className="dialog-actions">
      <button type="button" className="chip" disabled={busy} onClick={close}>取消</button>
      {saveButton}
    </div>}
    {actions && !readOnly && createPortal(saveButton, actions)}
  </div>
}

export function CreateMemoryDialog({parentId, close, created}: {
  parentId: string; close: () => void; created: (node: LibraryNode) => void
}) {
  const [busy, setBusy] = useState(false)
  const [toolbar,setToolbar] = useState<HTMLDivElement | null>(null)
  const [dirty, setDirty] = useState(false)
  const titleInput = useRef<HTMLTextAreaElement>(null)
  usePwaUpdateGuard({dirty, busy})

  function dismiss() {
    if (!dirty || window.confirm('放弃尚未保存的记忆？')) close()
  }

  return <Dialog title="新建记忆" className="memory-create" headerActions={<div ref={setToolbar} inert={busy} />} initialFocus={titleInput} close={dismiss} closeDisabled={busy}>
    <MemoryForm toolbar={toolbar} close={dismiss} titleInput={titleInput} busy={busy} setBusy={setBusy} dirtyChanged={setDirty} save={async values => {
      const result = await requestMemory('', mutation('POST', {...values, parentId}))
      notifyLibraryChanged()
      created(result.entry)
      return result
    }} />
  </Dialog>
}

export function MemoryEditor({toolbar, node, actions, busy, setBusy, dirtyChanged, updated}: {
  toolbar: HTMLElement | null; node: LibraryNode; actions: HTMLSpanElement | null; busy: boolean; setBusy: (busy: boolean) => void
  dirtyChanged: (dirty: boolean) => void; updated: (node: LibraryNode) => void
}) {
  const [document, setDocument] = useState<MemoryDocument>()
  const [issue, setIssue] = useState('')
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    const controller = new AbortController()
    setIssue('')
    void requestMemory(node.id, {signal: controller.signal}).then(memory => {
      if (!controller.signal.aborted) {
        setDocument(memory)
        updated(memory.entry)
      }
    }).catch(reason => {
      if (!controller.signal.aborted) setIssue(errorMessage(reason))
    })
    return () => controller.abort()
  }, [node.id, attempt, updated])

  return <div className="node-preview-content memory-editor workspace-page">
    {document ? <MemoryForm toolbar={toolbar} initial={document} actions={actions} readOnly={!document.entry.canEditContent}
      busy={busy} setBusy={setBusy} dirtyChanged={dirtyChanged} reload={async () => {
        const memory = await requestMemory(node.id)
        updated(memory.entry)
        return memory
      }} save={async (values, revision) => {
        const options = mutation('PUT', values)
        const headers = new Headers(options.headers)
        if (revision) headers.set('If-Match', revision)
        const memory = await requestMemory(node.id, {...options, headers})
        updated(memory.entry)
        notifyLibraryChanged()
        return memory
      }} /> : <div className="node-empty" role="status">
      {issue || '正在读取记忆…'}
      {issue && <button className="chip" onClick={() => setAttempt(value => value + 1)}>重试</button>}
    </div>}
  </div>
}
