import { t } from '../../../web/src/shared/i18n'
import { Suspense, useContext, useEffect, useId, useRef, useState, type MouseEvent } from 'react'
import {
  Download, File, FileAudio, FileImage, FileSpreadsheet, FileText, FileVideo, Folder, Presentation,
} from 'lucide-react'
import { download, prepareFilePreview, type FilePreviewGrant } from '../../../web/src/shared/api/transfers'
import { FileMedia } from './media/file-media'
import {
  filePreviewKind, fileTypeLabel, isHTMLFile, isMediaPreview, mediaPreviewHint, type FilePreviewKind,
  type PreviewFile,
} from './file-preview-types'
import { HTMLCard } from '@clara/chat/web/messages/content/html-card'
import { ReplyControls } from '@clara/chat/web/messages/reply-controls'
import { TooltipButton } from '../../../web/src/shared/ui/tooltip'
import { formatBytes } from '../../../web/src/shared/lib/format-bytes'
import { openLibraryFilePath, openLibraryFolderPath } from '@clara/storage/web/library-nodes'
import {
  FileFormatContent, FilePreviewBoundary, PreviewError, readPreview, useHTMLSource,
  type PreviewContent, type Report,
} from './preview-content'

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

function FileFacts({file, grant, id}: {file: PreviewFile; grant?: FilePreviewGrant; id?: string}) {
  const size = file.directory ? undefined : grant?.size ?? file.size
  return <span id={id} className="file-preview-facts">
    <span>{file.directory ? t('documents.folder') : fileTypeLabel(file.name, grant?.contentType ?? file.mime)}</span>
    {size !== undefined && <span>{formatBytes(BigInt(size))}</span>}
  </span>
}

export function DownloadFileButton({file, report, closeMenu}: {file: PreviewFile; report: Report; closeMenu?: () => void}) {
  if (file.directory) return null
  const label = t('documents.downloadNamed', { name: file.name })
  function save() {
    closeMenu?.()
    void download(file.path, file.name).catch(report)
  }
  if (closeMenu) return <button type="button" className="nav-row" aria-label={label} onClick={save}>
    <Download aria-hidden="true" />{t('documents.download')}
  </button>
  return <TooltipButton className="icon" label={label} tooltip={t('documents.download')} side="above" onClick={save}>
    <Download aria-hidden="true" />
  </TooltipButton>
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
  const retry = <PreviewError message={t('documents.previewError')} retry={() => setAttempt(value => value + 1)} />
  if (failed) return retry
  if (!content) return <p role="status">{t('documents.loadingPreview')}</p>
  const kind = filePreviewKind(content.grant.contentType)
  return <FilePreviewBoundary key={attempt} fallback={retry}>
    {isMediaPreview(kind)
      ? <FileMedia file={file} kind={kind} grant={content.grant} renew={load} onError={() => setFailed(true)} />
      : kind && content.data ? <Suspense fallback={<p role="status">{t('documents.opening')}</p>}>
          <FileFormatContent kind={kind} data={content.data} name={file.name} editable={false} onDraft={() => {}} />
        </Suspense> : <p className="subtle" role="status">{content.error || t('documents.unsupportedFile')}</p>}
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
    const status = grantFailed ? <PreviewError message={t('documents.previewError')} retry={() => {
      setGrantFailed(false)
      setAttempt(value => value + 1)
    }} /> : content && <span role="status">{content.error || (html === '' ? t('documents.emptyFile') : t('documents.unsupportedFile'))}</span>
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
    <button type="button" className="message-file-details-row" aria-label={(file.directory ? t('documents.openFolder') : t('documents.previewPrefix')) + file.name}
      aria-describedby={facts} title={file.name} onClick={view}>{fileDetails}</button>
  </div>

  return <div className="message-file" data-sticker={image && file.sendType === 'sticker' || undefined} ref={container}>
    {image ? (
      <button type="button" className="file-image-open" aria-label={t('documents.preview', { name: file.name })} onClick={view}>
        {grant && !mediaFailed ? <FileMedia file={file} kind="image" grant={grant} onError={() => setMediaFailed(true)} /> :
          <span className="file-image-placeholder">
            <FileImage aria-hidden="true" />{mediaFailed || grantFailed ? t('documents.imagePreviewError') : t('documents.imagePreview')}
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
