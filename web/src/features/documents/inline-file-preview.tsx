import { Suspense, useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Code, File, SquarePen } from 'lucide-react'
import { DisplayError, checkHttpResponse, errorMessage } from '../../shared/errors/errors'
import {
  downloadResource, isConversationFile, prepareDownload, libraryRequest, uploadResource, type FilePreviewGrant,
} from '../../shared/api/transfers'
import { ConfirmAction, Dialog } from '../../shared/ui/dialog'
import { FileMedia } from './media/file-media'
import { filePreviewKind, isHTMLFile, isMediaPreview, type PreviewFile } from './file-preview-types'
import { HTMLFileViewer, HTMLLoading } from '../chat/messages/content/html-card'
import { TooltipButton } from '../../shared/ui/tooltip'
import type { LibraryNode } from '../library/library-nodes'
import { ImagePlaceholder } from '../../shared/ui/preview-image'
import { ImageCanvas } from './media/image-canvas'
import {
  FileFormatContent, FilePreviewBoundary, PreviewError, readPreview, useHTMLSource,
  type PreviewContent, type Report,
} from './preview-content'

type FileDraft = Blob | (() => Promise<Blob>)

function suggestedCopyPath(name: string) {
  const dot = name.lastIndexOf('.')
  return dot > 0 ? `/${name.slice(0, dot)}（副本）${name.slice(dot)}` : `/${name}（副本）`
}

export function InlineFilePreview({toolbar, file, node, initialGrant, close, report, onSaved, dirtyChanged, saving, setSaving, actions, zoomActions}: {
  initialGrant?: FilePreviewGrant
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
      const grant = !attempt && initialGrant ? initialGrant : await prepareDownload({kind:'library',entryId:node.id},'preview',request.signal)
      if (request.signal.aborted) return
      const result = await readPreview(grant, request.signal)
      if (!request.signal.aborted) setContent(result)
    })().catch(() => {
      if (!request.signal.aborted) setFailure('无法加载文件预览')
    }).finally(() => {
      if (!request.signal.aborted) setLoading(false)
    })
    return () => request.abort()
  }, [attempt, node.id, initialGrant])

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
  const loadingStatus = node.blurhash ? <div className="image-canvas"><ImagePlaceholder preview={node} /></div> : htmlFile ? <HTMLLoading /> : <p role="status">正在加载预览…</p>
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
            {content && kind==='image' ? <ImageCanvas key={content.grant.url} preview={content.grant} src={content.grant.url} name={file.name}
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
