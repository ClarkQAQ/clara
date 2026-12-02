import { Component, lazy, Suspense, useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { Download, File, FileAudio, FileImage, FileSpreadsheet, FileText, FileVideo, Presentation, SquarePen, X } from 'lucide-react'
import { DisplayError, checkHttpResponse, errorMessage } from './errors'
import { download, isConversationFile, prepareFilePreview, uploadResource, type FilePreviewGrant } from './api'
import { ConfirmAction, Dialog } from './dialog'
import { FileMedia } from './file-media'
import { filePreviewKind, fileTypeLabel, isMediaPreview, type FilePreviewKind, type PreviewFile } from './file-preview-types'
import { TooltipButton } from './tooltip'
import { formatBytes } from './workspace'
import './file-preview.css'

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

function suggestedCopyPath(name: string) {
  const dot = name.lastIndexOf('.')
  return dot > 0 ? `/${name.slice(0, dot)}（副本）${name.slice(dot)}` : `/${name}（副本）`
}

function FileFacts({file, grant, id}: {file: PreviewFile; grant?: FilePreviewGrant; id?: string}) {
  const size = grant?.size ?? file.size
  return <span id={id} className="file-preview-facts">
    <span>{fileTypeLabel(file.name, grant?.contentType ?? file.mime)}</span>
    {size !== undefined && <span>{formatBytes(BigInt(size))}</span>}
  </span>
}

export function DownloadFileButton({file, report}: {file: PreviewFile; report: Report}) {
  return <TooltipButton className="icon" label={'下载 ' + file.name} tooltip="下载" side="above"
    onClick={() => void download(file.path, file.name).catch(report)}><Download aria-hidden="true" /></TooltipButton>
}

export function FileAttachment({file, report}: {file: PreviewFile; report: Report}) {
  const facts = useId()
  const container = useRef<HTMLDivElement>(null)
  const [visible, setVisible] = useState(false)
  const [grant, setGrant] = useState<FilePreviewGrant>()
  const [grantFailed, setGrantFailed] = useState(false)
  const [mediaFailed, setMediaFailed] = useState(false)
  const [open, setOpen] = useState(false)

  useEffect(() => {
    const element = container.current
    if (!element) return
    if (typeof IntersectionObserver === 'undefined') {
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
  }, [])

  useEffect(() => {
    if (!visible) return
    const request = new AbortController()
    void prepareFilePreview(file.path, request.signal).then(result => {
      if (!request.signal.aborted) setGrant(result)
    }).catch(() => {
      if (!request.signal.aborted) setGrantFailed(true)
    })
    return () => request.abort()
  }, [file.path, visible])

  const kind = filePreviewKind(grant?.contentType ?? '')
  const Icon = fileIcon(kind ?? filePreviewKind(file.mime ?? ''))
  const imageHint = file.mime?.startsWith('image/') || /\.(?:avif|bmp|gif|heic|heif|ico|jpe?g|png|webp)$/i.test(file.name)
  const image = kind === 'image' || (!grant && imageHint)
  const view = () => setOpen(true)
  const fileDetails = <>
    <Icon aria-hidden="true" />
    <span className="message-file-details"><span className="file-preview-name">{file.name}</span><FileFacts file={file} grant={grant} id={facts} /></span>
  </>
  const fileCard = <div className="message-file-card">
    {kind || grantFailed ?
      <button type="button" className="message-file-details-row" aria-label={'预览 ' + file.name}
        aria-describedby={facts} title={file.name} onClick={view}>{fileDetails}</button> :
      <span className="message-file-details-row" title={file.name}>{fileDetails}</span>}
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
        <FileMedia file={file} kind={kind} grant={grant} onError={() => setMediaFailed(true)} />
      </FilePreviewBoundary> : fileCard}
    {open && <FilePreviewDialog file={file} initial={grant} imageOnly={image} copyOnly close={() => setOpen(false)} report={report} />}
  </div>
}

export function FilePreviewDialog({ file, initial, imageOnly = false, copyOnly = false, close, report, onSaved }: {
  file: PreviewFile; initial?: FilePreviewGrant; imageOnly?: boolean; copyOnly?: boolean; close: () => void; report: Report; onSaved?: () => void
}) {
  const [content, setContent] = useState<PreviewContent>()
  const [loading, setLoading] = useState(true)
  const [failure, setFailure] = useState('')
  const [attempt, setAttempt] = useState(0)
  const [editing, setEditing] = useState(false)
  const [editableData, setEditableData] = useState<ArrayBuffer>()
  const [editorSession, setEditorSession] = useState(0)
  const [draft, setDraft] = useState<FileDraft>()
  const [saving, setSaving] = useState(false)
  const [saveError, setSaveError] = useState('')
  const [conflict, setConflict] = useState(false)
  const [discard, setDiscard] = useState<'close' | 'edit'>()
  const copyRequired = copyOnly || isConversationFile(file.path)
  const [copy, setCopy] = useState(copyRequired)
  const [copyPath, setCopyPath] = useState(() => suggestedCopyPath(file.name))
  const pending = useRef(false)
  const previewBody = useRef<HTMLDivElement>(null)
  const editButton = useRef<HTMLButtonElement>(null)
  const lightboxClose = useRef<HTMLButtonElement>(null)
  const filePath = file.path
  const initialGrant = useRef(initial)
  const canEdit = editableData !== undefined && editableData === content?.data

  useEffect(() => {
    const request = new AbortController()
    void (async () => {
      const cached = initialGrant.current
      const grant = !attempt && cached && cached.expiresAt > Date.now() + 5000
        ? cached : await prepareFilePreview(filePath, request.signal)
      if (request.signal.aborted) return
      const kind = filePreviewKind(grant.contentType)
      if (!kind || isMediaPreview(kind)) {
        setContent({grant})
        return
      }
      if (grant.size > previewByteLimit(kind)) {
        setContent({grant, error: '文件过大，无法在此预览'})
        return
      }
      const response = await fetch(grant.url, {signal: request.signal, credentials: 'omit'})
      checkHttpResponse(response, '无法读取文件')
      const data = await response.arrayBuffer()
      if (!request.signal.aborted) setContent({grant, data})
    })().catch(() => {
      if (!request.signal.aborted) setFailure('无法加载文件预览')
    }).finally(() => {
      if (!request.signal.aborted) setLoading(false)
    })
    return () => request.abort()
  }, [attempt, filePath])

  useLayoutEffect(() => {
    if (discard) return
    if (editing) {
      const body = previewBody.current
      const input = body?.querySelector<HTMLElement>('textarea, input, [contenteditable="true"]')
      const target = input ?? body
      target?.focus({preventScroll: true})
    } else if (editorSession && canEdit) {
      editButton.current?.focus({preventScroll: true})
    }
  }, [canEdit, discard, editing, editorSession])

  function retry() {
    setFailure('')
    setContent(undefined)
    setLoading(true)
    setAttempt(value => value + 1)
  }

  function endEdit() {
    setDraft(undefined)
    setEditing(false)
    setEditorSession(session => session + 1)
    setSaveError('')
    setConflict(false)
    setCopy(copyRequired)
  }

  function requestClose() {
    if (pending.current) return
    if (draft !== undefined) setDiscard('close')
    else close()
  }

  async function save() {
    if (pending.current || draft === undefined || !content) return
    const path = copy ? copyPath.trim() : filePath
    if (!path.startsWith('/') || path.endsWith('/') || path.slice(1).split('/').some(part =>
      !part || part === '.' || part === '..' || part.includes('\\')) || isConversationFile(path)) {
      setSaveError('请输入有效的文件路径')
      return
    }
    pending.current = true
    setSaving(true)
    setSaveError('')
    try {
      const body = typeof draft === 'function' ? await draft() : draft
      const data = await body.arrayBuffer()
      const revision = copy ? undefined : '"' + content.grant.revision + '"'
      const response = await uploadResource({kind: 'file', path}, body, {overwrite: !copy, revision})
      if (response.status === 412) {
        setConflict(true)
        throw new DisplayError('文件已在其他位置更新。可以将当前内容另存为新文件。')
      }
      if (copy && response.status === 409) throw new DisplayError('该路径已有文件，请换一个路径')
      checkHttpResponse(response, '无法保存文件')
      onSaved?.()
      if (copy) {
        close()
        return
      }
      const etag = response.headers.get('ETag')
      setContent({grant: {...content.grant, revision: etag?.replace(/^"|"$/g, '') || content.grant.revision, size: body.size}, data})
      endEdit()
      if (!etag) retry()
    } catch (error) {
      setSaveError(errorMessage(error))
    } finally {
      pending.current = false
      setSaving(false)
    }
  }

  const kind = filePreviewKind(content?.grant.contentType ?? '')
  const image = imageOnly || (content ? kind : filePreviewKind(initial?.contentType ?? '')) === 'image'
  const office = kind === 'docx' || kind === 'xlsx' || kind === 'pptx'
  const unavailable = <p role="status">{kind === 'video' ? '无法预览此媒体' : '无法预览此文件'}</p>
  useLayoutEffect(() => {
    if (image) lightboxClose.current?.focus({preventScroll: true})
  }, [image])
  return <>
    <Dialog title={file.name} className={`file-preview-dialog${image ? ' file-image-lightbox' : office ? ' file-preview-dialog-office' : ''}`}
      hideTitle={image} close={requestClose} closeDisabled={saving}
      headerActions={<>
        {canEdit && !editing && <TooltipButton ref={editButton} className="icon" label="编辑文件" onClick={() => setEditing(true)}>
          <SquarePen aria-hidden="true" />
        </TooltipButton>}
        {!image && <DownloadFileButton file={file} report={report} />}
      </>}>
      {!image && <FileFacts file={file} grant={content?.grant} />}
      <div ref={previewBody} className="file-preview-body" aria-busy={loading} tabIndex={-1} inert={saving}>
        {loading ? <p role="status">正在加载预览…</p> : failure ? <div className="file-preview-state" role="status">
          <span>{failure}</span><button type="button" className="chip" onClick={retry}>重试</button>
        </div> : image && kind !== 'image' ? <p role="status">无法预览图片</p> :
          content?.error ? <p role="status">{content.error}</p> : <FilePreviewBoundary key={filePath} fallback={unavailable}>
            {content && isMediaPreview(kind) ?
              <FileMedia file={file} kind={kind} grant={content.grant} onError={() => setFailure(image ? '无法预览图片' : '无法预览此媒体')} /> :
              content?.data && kind && !isMediaPreview(kind) ? <Suspense fallback={<p role="status">正在打开文件…</p>}>
                <FileFormatContent key={editorSession} kind={kind} data={content.data} name={file.name} editable={editing}
                  onDraft={value => setDraft(() => value)} onEditableData={setEditableData} />
              </Suspense> : unavailable}
          </FilePreviewBoundary>}
      </div>
      {image && <div className="file-image-lightbox-actions">
        <span className="file-preview-name" title={file.name}>{file.name}</span>
        <DownloadFileButton file={file} report={report} />
        <TooltipButton className="icon" label="关闭" ref={lightboxClose} onClick={requestClose}><X aria-hidden="true" /></TooltipButton>
      </div>}
      {editing && <form className="file-preview-edit" onSubmit={event => {event.preventDefault(); void save()}}>
        {copy && <label>文件路径<input value={copyPath} onChange={event => setCopyPath(event.target.value)}
          required disabled={saving} /></label>}
        {saveError && <p role="alert">{saveError}</p>}
        <div className="dialog-actions">
          <button type="button" className="chip" disabled={saving} onClick={() => draft !== undefined ? setDiscard('edit') : endEdit()}>取消编辑</button>
          {conflict && !copy && <button type="button" className="chip" onClick={() => {setCopy(true); setSaveError('')}}>另存为</button>}
          <button type="submit" className="primary" disabled={saving || draft === undefined || (conflict && !copy)}>
            {saving ? '正在保存…' : copy ? '保存到文件' : '保存'}
          </button>
        </div>
      </form>}
    </Dialog>
    {discard && <ConfirmAction action={{title: '放弃编辑？', label: '放弃', danger: true,
      description: '尚未保存的更改将丢失。', run: async () => discard === 'close' ? close() : endEdit()}}
      close={() => setDiscard(undefined)} />}
  </>
}
