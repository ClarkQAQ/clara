import { Component, lazy, Suspense, useContext, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type MouseEvent, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { Code, Download, File, FileAudio, FileImage, FileSpreadsheet, FileText, FileVideo, Folder, Presentation, SquarePen } from 'lucide-react'
import { DisplayError, checkHttpResponse, errorMessage } from './errors'
import { download, downloadResource, isConversationFile, prepareFilePreview, prepareDownload, libraryRequest, uploadResource, type FilePreviewGrant } from './api'
import { ConfirmAction, Dialog } from './dialog'
import { FileMedia } from './file-media'
import { readUTF8 } from './file-format-text'
import { filePreviewKind, fileTypeLabel, isHTMLFile, isMediaPreview, mediaPreviewHint, type FilePreviewKind, type PreviewFile } from './file-preview-types'
import { HTMLCard, HTMLFileViewer, HTMLLoading } from './html-card'
import { ReplyControls } from './reply-blocks'
import { TooltipButton } from './tooltip'
import { formatBytes } from './workspace'
import './file-preview.css'

import { openLibraryFilePath, openLibraryFolderPath, type LibraryNode } from './library-nodes'
import { ImageCanvas } from './image-canvas'

type Report = (error: unknown) => void
type FileDraft = Blob | (() => Promise<Blob>)
type PreviewContent = {grant: FilePreviewGrant; data?: ArrayBuffer; error?: string}

const FileFormatContent = lazy(() => import('./file-format-content'))

class FilePreviewBoundary extends Component<{children: ReactNode; fallback: ReactNode}, {failed: boolean}> {
  state = {failed: false}

  static getDerivedStateFromError() {
    return {failed: true}
  }

  render() {
    return this.state.failed ? this.props.fallback : this.props.children
  }
}

function fileIcon(kind: FilePreviewKind | undefined) {
  switch (kind) {
    case 'image': return FileImage
    case 'audio': return FileAudio
    case 'video': return FileVideo
    case 'csv': case 'tsv': case 'xlsx': return FileSpreadsheet
    case 'text': case 'markdown': case 'docx': case 'pdf': return FileText
    case 'pptx': return Presentation
    default: return File
  }
}

function previewByteLimit(kind: FilePreviewKind) {
  switch (kind) {
    case 'docx': case 'xlsx': case 'pptx': return 24 * 1024 * 1024
    case 'pdf': return 48 * 1024 * 1024
    default: return 4 * 1024 * 1024
  }
}

async function readPreview(grant: FilePreviewGrant, signal: AbortSignal): Promise<PreviewContent> {
  const kind = filePreviewKind(grant.contentType)
  if (!kind || isMediaPreview(kind)) return {grant}
  if (grant.size > previewByteLimit(kind)) return {grant, error: '文件过大，无法在此预览'}
  const response = await fetch(grant.url, {signal, credentials: 'omit'})
  checkHttpResponse(response, '无法读取文件')
  return {grant, data: await response.arrayBuffer()}
}

function useHTMLSource(data?: ArrayBuffer) {
  return useMemo(() => {
    if (!data) return
    try { return readUTF8(data).text } catch { return undefined }
  }, [data])
}

function suggestedCopyPath(name: string) {
  const dot = name.lastIndexOf('.')
  return dot > 0 ? `/${name.slice(0, dot)}（副本）${name.slice(dot)}` : `/${name}（副本）`
}

function FileFacts({file, grant, id}: {file: PreviewFile; grant?: FilePreviewGrant; id?: string}) {
  const size = file.directory ? undefined : grant?.size ?? file.size
  return <span id={id} className="file-preview-facts">
    <span>{file.directory ? '文件夹' : fileTypeLabel(file.name, grant?.contentType ?? file.mime)}</span>
    {size !== undefined && <span>{formatBytes(BigInt(size))}</span>}
  </span>
}

function PreviewDownloadButton({name, run, report}: {name: string; run: () => Promise<void>; report: Report}) {
  return <TooltipButton className="icon" label={'下载 ' + name} tooltip="下载" side="above"
    onClick={() => void run().catch(report)}><Download aria-hidden="true" /></TooltipButton>
}

export function DownloadFileButton({file, report}: {file: PreviewFile; report: Report}) {
  if (file.directory) return null
  return <PreviewDownloadButton name={file.name} run={() => download(file.path, file.name)} report={report} />
}

function PreviewError({message, retry}: {message: string; retry: () => void}) {
  return <div className="file-preview-state" role="status">
    <span>{message}</span><button type="button" className="chip" onClick={retry}>重试</button>
  </div>
}

export function ReadOnlyFilePreview({file, load}: {
  file: PreviewFile; load: (signal: AbortSignal) => Promise<FilePreviewGrant>
}) {
  const [content, setContent] = useState<PreviewContent>()
  const [failed, setFailed] = useState(false)
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    const request = new AbortController()
    setContent(undefined)
    setFailed(false)
    void load(request.signal).then(grant => readPreview(grant, request.signal)).then(result => {
      if (!request.signal.aborted) setContent(result)
    }).catch(() => {
      if (!request.signal.aborted) setFailed(true)
    })
    return () => request.abort()
  }, [load, attempt])
  const retry = <PreviewError message="无法加载文件预览" retry={() => setAttempt(value => value + 1)} />
  if (failed) return retry
  if (!content) return <p role="status">正在加载预览…</p>
  const kind = filePreviewKind(content.grant.contentType)
  return <FilePreviewBoundary key={attempt} fallback={retry}>
    {isMediaPreview(kind)
      ? <FileMedia file={file} kind={kind} grant={content.grant} renew={load} onError={() => setFailed(true)} />
      : kind && content.data ? <Suspense fallback={<p role="status">正在打开文件…</p>}>
          <FileFormatContent kind={kind} data={content.data} name={file.name} editable={false} onDraft={() => {}} />
        </Suspense> : <p className="subtle" role="status">{content.error || '无法预览此文件'}</p>}
  </FilePreviewBoundary>
}

export function FileAttachment({file, canvasId, report}: {file: PreviewFile; canvasId?: string; report: Report}) {
  const facts = useId()
  const container = useRef<HTMLDivElement>(null)
  const controls = useContext(ReplyControls)
  const expanded = !!canvasId && controls?.expanded === canvasId
  const [visible, setVisible] = useState(false)
  const [content, setContent] = useState<PreviewContent>()
  const grant = content?.grant
  const html = useHTMLSource(content?.data)
  const [attempt, setAttempt] = useState(0)
  const [grantFailed, setGrantFailed] = useState(false)
  const [mediaFailed, setMediaFailed] = useState(false)
  const [open, setOpen] = useState(false)

  useEffect(() => {
    const element = container.current
    if (!element || file.directory || visible) return
    if (expanded || typeof IntersectionObserver === 'undefined') {
      setVisible(true)
      return
    }
    const observer = new IntersectionObserver(entries => {
      if (entries.some(entry => entry.isIntersecting)) {
        setVisible(true)
        observer.disconnect()
      }
    }, {rootMargin: '160px'})
    observer.observe(element)
    return () => observer.disconnect()
  }, [file.directory, expanded, visible])

  useEffect(() => {
    if (!visible || file.directory) return
    const request = new AbortController()
    void prepareFilePreview(file.path, request.signal).then(async grant => {
      if (request.signal.aborted) return
      const result = canvasId && isHTMLFile(file, grant.contentType)
        ? await readPreview(grant, request.signal) : {grant}
      if (!request.signal.aborted) setContent(result)
    }).catch(() => {
      if (!request.signal.aborted) setGrantFailed(true)
    })
    return () => request.abort()
  }, [file.path, file.name, file.mime, file.directory, visible, canvasId, attempt])

  if (canvasId) {
    const status = grantFailed ? <PreviewError message="无法加载文件预览" retry={() => {
      setGrantFailed(false)
      setAttempt(value => value + 1)
    }} /> : content && <span role="status">{content.error || (html === '' ? '空文件' : '无法预览此文件')}</span>
    return <div className="message-html" ref={container}>
      <HTMLCard title={file.name} source={html || undefined} status={status} report={report}
        attachment={{id: canvasId, open: () => void openLibraryFilePath(file.path).catch(report),
          download: <DownloadFileButton file={file} report={report} />}} />
    </div>
  }

  const kind = file.directory ? undefined : filePreviewKind(grant?.contentType ?? '')
  const Icon = file.directory ? Folder : fileIcon(kind ?? filePreviewKind(file.mime ?? ''))
  const hint = !file.directory && (grant ? (isMediaPreview(kind) ? kind : undefined) : mediaPreviewHint(file.name, file.mime))
  const image = hint === 'image'
  function view(event: MouseEvent<HTMLButtonElement>) {
    event.currentTarget.focus({preventScroll: true})
    container.current?.querySelector<HTMLMediaElement>('audio, video')?.pause()
    setOpen(true)
  }
  const fileDetails = <>
    <Icon aria-hidden="true" />
    <span className="message-file-details"><span className="file-preview-name">{file.name}</span><FileFacts file={file} grant={grant} id={facts} /></span>
  </>
  const fileCard = <div className="message-file-card">
    <button type="button" className="message-file-details-row" aria-label={(file.directory ? '打开文件夹 ' : '预览 ') + file.name}
      aria-describedby={facts} title={file.name} onClick={view}>{fileDetails}</button>
  </div>

  return <div className="message-file" ref={container}>
    {image ? (
      <button type="button" className="file-image-open" aria-label={'预览 ' + file.name} onClick={view}>
        {grant && !mediaFailed ? <FileMedia file={file} kind="image" grant={grant} onError={() => setMediaFailed(true)} /> :
          <span className="file-image-placeholder">
            <FileImage aria-hidden="true" />{mediaFailed || grantFailed ? '无法预览图片' : '预览图片'}
          </span>}
      </button>
    ) : grant && isMediaPreview(kind) && !mediaFailed ?
      <FilePreviewBoundary key={file.path} fallback={fileCard}>
        <FileMedia file={file} kind={kind} grant={grant} onPreview={view} preventResume={open} onError={() => setMediaFailed(true)} />
      </FilePreviewBoundary> : fileCard}
    {open && <OpenFilePreview file={file} close={() => setOpen(false)} report={report} />}
  </div>
}

export function OpenFilePreview({file,close,report}: {
  file: PreviewFile; close:()=>void; report:Report
}) {
  const callbacks = useRef({close,report})
  callbacks.current = {close,report}
  useEffect(()=>{
    const controller = new AbortController()
    const open = file.directory ? openLibraryFolderPath : openLibraryFilePath
    void open(file.path,controller.signal).catch(e=>{
      if(!controller.signal.aborted)callbacks.current.report(e)
    }).finally(()=>{if(!controller.signal.aborted)callbacks.current.close()})
    return ()=>controller.abort()
  },[file.path,file.directory])
  return null
}

export function InlineFilePreview({toolbar, file, node, close, report, onSaved, dirtyChanged, saving, setSaving, actions, zoomActions}: {
  toolbar: HTMLElement | null; file:PreviewFile; node:LibraryNode; close:()=>void; report:Report; onSaved:()=>void; dirtyChanged:(dirty:boolean)=>void
  saving:boolean;setSaving:(busy:boolean)=>void; actions:HTMLSpanElement | null; zoomActions:HTMLSpanElement | null
}) {
  const editForm = useId()
  const [content, setContent] = useState<PreviewContent>()
  const [loading, setLoading] = useState(true)
  const [failure, setFailure] = useState('')
  const [attempt, setAttempt] = useState(0)
  const [editMode, setEditMode] = useState<'formatted' | 'source'>()
  const [editableData, setEditableData] = useState<ArrayBuffer>()
  const [editorSession, setEditorSession] = useState(0)
  const [draft, setDraft] = useState<FileDraft>()
  const [saveError, setSaveError] = useState('')
  const [conflict, setConflict] = useState(false)
  const [discard, setDiscard] = useState<'close' | 'edit'>()
  const [saveAs, setSaveAs] = useState<'editing' | 'saved'>()
  const [copyError, setCopyError] = useState('')
  const pending = useRef(false)
  const previewBody = useRef<HTMLDivElement>(null)
  const editButton = useRef<HTMLButtonElement>(null)
  const sourceEditButton = useRef<HTMLButtonElement>(null)
  const saveButton = useRef<HTMLButtonElement>(null)
  const copyPathInput = useRef<HTMLInputElement>(null)
  const returnToSourceButton = useRef(false)
  const filePath = file.path
  const needsCopy = !node.canEditContent || conflict
  useEffect(()=>{dirtyChanged(draft!==undefined);return ()=>dirtyChanged(false)},[dirtyChanged,draft])
  const kind = filePreviewKind(content?.grant.contentType ?? '')
  const htmlFile = isHTMLFile(file, content?.grant.contentType)
  const htmlSource = useHTMLSource(htmlFile ? content?.data : undefined)
  const directText = !htmlFile && (kind === 'text' || kind === 'markdown')
  const editing = directText || editMode !== undefined
  const canEdit = editableData !== undefined && editableData === content?.data
  const canEditSource = htmlSource !== undefined || !!content?.data && (kind === 'csv' || kind === 'tsv')

  useEffect(() => {
    const request = new AbortController()
    void (async () => {
      const grant = await prepareDownload({kind:'library',entryId:node.id},'preview',request.signal)
      if (request.signal.aborted) return
      const result = await readPreview(grant, request.signal)
      if (!request.signal.aborted) setContent(result)
    })().catch(() => {
      if (!request.signal.aborted) setFailure('无法加载文件预览')
    }).finally(() => {
      if (!request.signal.aborted) setLoading(false)
    })
    return () => request.abort()
  }, [attempt, node.id])

  useLayoutEffect(() => {
    if (discard) return
    if (editing) {
      const body = previewBody.current
      const input = body?.querySelector<HTMLElement>(':is(textarea, input, [contenteditable="true"]):not([hidden], [hidden] *)')
      const target = input ?? body
      target?.focus({preventScroll: true})
    } else if (editorSession) {
      const button = returnToSourceButton.current ? sourceEditButton : editButton
      button.current?.focus({preventScroll: true})
    }
  }, [canEdit, discard, editing, editorSession])

  useLayoutEffect(() => {
    if (saveAs === 'saved') close()
  }, [close, saveAs])

  function retry() {
    setFailure('')
    setContent(undefined)
    setLoading(true)
    setAttempt(value => value + 1)
  }

  function endEdit() {
    dirtyChanged(false)
    setDraft(undefined)
    setEditMode(undefined)
    setEditorSession(session => session + 1)
    setSaveError('')
    setConflict(false)
  }

  function requestClose() {
    if (pending.current) return
    if (draft !== undefined) setDiscard('close')
    else close()
  }

  function cancelEdit() {
    if (directText) requestClose()
    else if (draft !== undefined) setDiscard('edit')
    else endEdit()
  }

  function submitEdit() {
    if (pending.current || draft === undefined) return
    if (needsCopy) {
      saveButton.current?.focus({preventScroll: true})
      setCopyError('')
      setSaveAs('editing')
    } else {
      void save()
    }
  }

  function closeSaveAs() {
    if (!pending.current) setSaveAs(undefined)
  }

  async function save(newPath?: string) {
    if (pending.current || draft === undefined || !content) return
    const copy = newPath !== undefined
    const path = newPath?.trim() ?? filePath
    const setError = copy ? setCopyError : setSaveError
    if (copy && (!path.startsWith('/') || path.endsWith('/') || path.slice(1).split('/').some(part =>
      !part || part === '.' || part === '..' || part.includes('\\')) || isConversationFile(path))) {
      setError('请输入有效的文件路径')
      return
    }
    pending.current = true
    setSaving(true)
    setError('')
    try {
      const body = typeof draft === 'function' ? await draft() : draft
      const data = await body.arrayBuffer()
      const response = copy ? await uploadResource({kind:'file',path}, body) :
        await libraryRequest('content',{id:node.id},{method:'PUT',body,headers:{'If-Match':'"'+content.grant.revision+'"'}})
      if (!copy && (response.status === 409 || response.status === 412)) {
        setConflict(true)
        throw new DisplayError('文件已在其他位置更新。')
      }
      if (copy && response.status === 409) throw new DisplayError('该路径已有文件，请换一个路径')
      checkHttpResponse(response, '无法保存文件')
      onSaved?.()
      if (copy) {
        endEdit()
        setSaveAs('saved')
        return
      }
      const etag = response.headers.get('ETag')
      setContent({grant: {...content.grant, revision: etag?.replace(/^"|"$/g, '') || content.grant.revision, size: body.size}, data})
      endEdit()
      if (!etag) retry()
    } catch (error) {
      setError(errorMessage(error))
    } finally {
      pending.current = false
      setSaving(false)
    }
  }

  const unavailable = <div className="node-empty"><File/><strong>{content?.error || '无法预览'}</strong><span>{file.name}</span>
    <button className="chip" onClick={()=>void downloadResource({kind:'library',entryId:node.id,name:file.name}).catch(report)}>下载文件</button>
  </div>
  const loadingStatus = htmlFile ? <HTMLLoading /> : <p role="status">正在加载预览…</p>
  const htmlPreview = htmlSource === undefined ? unavailable : htmlSource ?
    <HTMLFileViewer source={htmlSource} title={file.name} toolbar={toolbar} close={close} report={report} /> :
    <p className="subtle" role="status">空文件</p>
  const hasEditActions = editing && (!directText || canEdit)
  const controls = <>
    {!editing && canEdit && !htmlFile && <TooltipButton ref={editButton} className="icon" label="编辑文件" onClick={() => {
      returnToSourceButton.current = false
      setEditMode('formatted')
    }}><SquarePen aria-hidden="true" /></TooltipButton>}
    {!editing && canEditSource && <TooltipButton ref={sourceEditButton} className="icon" label="编辑原文" onClick={() => {
      returnToSourceButton.current = true
      setEditMode('source')
    }}>{htmlFile ? <SquarePen aria-hidden="true" /> : <Code aria-hidden="true" />}</TooltipButton>}
    {hasEditActions && <>
      {!directText && <button type="button" className="chip" disabled={saving} onClick={cancelEdit}>取消编辑</button>}
      <button ref={saveButton} type="submit" form={editForm} className="primary" disabled={saving || draft === undefined}
        aria-haspopup={needsCopy ? 'dialog' : undefined}>
        {needsCopy ? '另存为' : saving ? '正在保存…' : '保存'}
      </button>
    </>}
  </>
  return <>
    {actions && createPortal(controls, actions)}
    <div className="node-preview-content" data-html={htmlFile || undefined}>
      {hasEditActions && <form id={editForm} className="file-preview-edit" hidden={!saveError}
        onSubmit={event => {event.preventDefault(); submitEdit()}}>
        {saveError && <p role="alert">{saveError}</p>}
      </form>}
      <div ref={previewBody} className="file-preview-body" aria-busy={loading} tabIndex={-1} inert={saving}>
        {loading ? loadingStatus : failure ? <PreviewError message={failure} retry={retry} /> :
          content?.error ? unavailable : <FilePreviewBoundary key={filePath} fallback={unavailable}>
            {content && kind==='image' ? <ImageCanvas key={content.grant.url} src={content.grant.url} name={file.name}
              actions={zoomActions} onError={()=>setFailure('无法预览图片')} /> : content && isMediaPreview(kind) ?
              <FileMedia nodeId={node.id} file={file} kind={kind} grant={content.grant} onError={() => setFailure(kind === 'image' ? '无法预览图片' : '无法预览此媒体')} /> :
              htmlFile && !editing ? htmlPreview :
              content?.data && kind && !isMediaPreview(kind) ? <Suspense fallback={<p role="status">正在打开文件…</p>}>
                <FileFormatContent key={editorSession} kind={kind} data={content.data} name={file.name} editable={editing}
                  path={file.path} rawText={editMode === 'source'} toolbar={toolbar}
                  onDraft={value => setDraft(() => value)} onEditableData={setEditableData} />
              </Suspense> : unavailable}
          </FilePreviewBoundary>}
      </div>
    </div>
    {saveAs === 'editing' && <Dialog title="另存为" className="file-preview-save-as" close={closeSaveAs}
      closeDisabled={saving} initialFocus={copyPathInput}>
      <form className="work-form" onSubmit={event => {
        event.preventDefault()
        void save(String(new FormData(event.currentTarget).get('path') ?? ''))
      }}>
        <label>文件路径<input ref={copyPathInput} name="path" defaultValue={suggestedCopyPath(file.name)} required disabled={saving} /></label>
        {copyError && <p role="alert">{copyError}</p>}
        <div className="dialog-actions">
          <button type="button" className="chip" onClick={closeSaveAs} disabled={saving}>取消</button>
          <button type="submit" className="primary" disabled={saving}>{saving ? '正在保存…' : '保存'}</button>
        </div>
      </form>
    </Dialog>}
    {discard && <ConfirmAction action={{title: '放弃编辑？', label: '放弃', danger: true,
      description: '尚未保存的更改将丢失。', run: async () => {endEdit(); if(discard==='close')close()}}}
      close={() => setDiscard(undefined)} />}
  </>
}
