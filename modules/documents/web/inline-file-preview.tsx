import { useErrorMessage } from '../../../web/src/shared/errors/use-error-message'
import { t } from '../../../web/src/shared/i18n'
import { Suspense, useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Code, File, SquarePen } from 'lucide-react'
import { DisplayError, checkHttpResponse } from '../../../web/src/shared/errors/errors'
import {
  downloadResource, isConversationFile, prepareDownload, libraryRequest, uploadResource, type FilePreviewGrant,
} from '../../../web/src/shared/api/transfers'
import { ConfirmAction, Dialog } from '../../../web/src/shared/ui/dialog'
import { FileMedia } from './media/file-media'
import { filePreviewKind, isHTMLFile, isMediaPreview, type PreviewFile } from './file-preview-types'
import { HTMLFileViewer, HTMLLoading } from '@clara/chat/web/messages/content/html-card'
import { TooltipButton } from '../../../web/src/shared/ui/tooltip'
import type { LibraryNode } from '@clara/storage/web/library-nodes'
import { ImagePlaceholder } from '../../../web/src/shared/ui/preview-image'
import { ImageCanvas } from './media/image-canvas'
import {
  FileFormatContent, FilePreviewBoundary, PreviewError, readPreview, useHTMLSource,
  type PreviewContent, type Report,
} from './preview-content'

type FileDraft = Blob | (() => Promise<Blob>)

function suggestedCopyPath(name: string) {
  const dot = name.lastIndexOf('.')
  return dot > 0 ? t('documents.copyExtension', { name: name.slice(0, dot), extension: name.slice(dot) }) : t('documents.copyName', { name })
}

export function InlineFilePreview({toolbar, file, node, initialGrant, close, report, onSaved, dirtyChanged, saving, setSaving, actions, zoomActions}: {
  initialGrant?: FilePreviewGrant
  toolbar: HTMLElement | null; file:PreviewFile; node:LibraryNode; close:()=>void; report:Report; onSaved:()=>void; dirtyChanged:(dirty:boolean)=>void
  saving:boolean;setSaving:(busy:boolean)=>void; actions:HTMLSpanElement | null; zoomActions:HTMLSpanElement | null
}) {
  const editForm = useId()
  const [content, setContent] = useState<PreviewContent>()
  const [loading, setLoading] = useState(true)
  const [failure, setFailure] = useState<'documents.previewError' | 'documents.imagePreviewError' | 'documents.mediaError'>()
  const [attempt, setAttempt] = useState(0)
  const [editMode, setEditMode] = useState<'formatted' | 'source'>()
  const [editableData, setEditableData] = useState<ArrayBuffer>()
  const [editorSession, setEditorSession] = useState(0)
  const [draft, setDraft] = useState<FileDraft>()
  const [saveError, setSaveError] = useErrorMessage()
  const [conflict, setConflict] = useState(false)
  const [discard, setDiscard] = useState<'close' | 'edit'>()
  const [saveAs, setSaveAs] = useState<'editing' | 'saved'>()
  const [copyError, setCopyError] = useErrorMessage()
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
      if (!request.signal.aborted) setFailure('documents.previewError')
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
    setFailure(undefined)
    setContent(undefined)
    setLoading(true)
    setAttempt(value => value + 1)
  }

  function endEdit() {
    dirtyChanged(false)
    setDraft(undefined)
    setEditMode(undefined)
    setEditorSession(session => session + 1)
    setSaveError(undefined)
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
      setCopyError(undefined)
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
      setError(new DisplayError(() => t('documents.pathInvalid')))
      return
    }
    pending.current = true
    setSaving(true)
    setError(undefined)
    try {
      const body = typeof draft === 'function' ? await draft() : draft
      const data = await body.arrayBuffer()
      const response = copy ? await uploadResource({kind:'file',path}, body) :
        await libraryRequest('content',{id:node.id},{method:'PUT',body,headers:{'If-Match':'"'+content.grant.revision+'"'}})
      if (!copy && (response.status === 409 || response.status === 412)) {
        setConflict(true)
        throw new DisplayError(() => t('documents.changedElsewhere'))
      }
      if (copy && response.status === 409) throw new DisplayError(() => t('documents.exists'))
      checkHttpResponse(response, () => t('documents.saveFailed'))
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
      setError(error)
    } finally {
      pending.current = false
      setSaving(false)
    }
  }

  const unavailable = <div className="node-empty"><File/><strong>{content?.error || t('documents.unavailable')}</strong><span>{file.name}</span>
    <button className="chip" onClick={()=>void downloadResource({kind:'library',entryId:node.id,name:file.name}).catch(report)}>{t('documents.downloadFile')}</button>
  </div>
  const loadingStatus = node.blurhash ? <div className="image-canvas"><ImagePlaceholder preview={node} /></div> : htmlFile ? <HTMLLoading /> : <p role="status">{t('documents.loadingPreview')}</p>
  const htmlPreview = htmlSource === undefined ? unavailable : htmlSource ?
    <HTMLFileViewer source={htmlSource} title={file.name} toolbar={toolbar} close={close} report={report} /> :
    <p className="subtle" role="status">{t('documents.emptyFile')}</p>
  const hasEditActions = editing && (!directText || canEdit)
  const controls = <>
    {!editing && canEdit && !htmlFile && <TooltipButton ref={editButton} className="icon" label={t('documents.editFile')} onClick={() => {
      returnToSourceButton.current = false
      setEditMode('formatted')
    }}><SquarePen aria-hidden="true" /></TooltipButton>}
    {!editing && canEditSource && <TooltipButton ref={sourceEditButton} className="icon" label={t('documents.editSource')} onClick={() => {
      returnToSourceButton.current = true
      setEditMode('source')
    }}>{htmlFile ? <SquarePen aria-hidden="true" /> : <Code aria-hidden="true" />}</TooltipButton>}
    {hasEditActions && <>
      {!directText && <button type="button" className="chip" disabled={saving} onClick={cancelEdit}>{t('documents.cancelEdit')}</button>}
      <button ref={saveButton} type="submit" form={editForm} className="primary" disabled={saving || draft === undefined}
        aria-haspopup={needsCopy ? 'dialog' : undefined}>
        {needsCopy ? t('documents.saveAs') : saving ? t('common.saving') : t('common.save')}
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
        {loading ? loadingStatus : failure ? <PreviewError message={t(failure)} retry={retry} /> :
          content?.error ? unavailable : <FilePreviewBoundary key={filePath} fallback={unavailable}>
            {content && kind==='image' ? <ImageCanvas key={content.grant.url} preview={content.grant} src={content.grant.url} name={file.name}
              actions={zoomActions} onError={()=>setFailure('documents.imagePreviewError')} /> : content && isMediaPreview(kind) ?
              <FileMedia nodeId={node.id} file={file} kind={kind} grant={content.grant} onError={() => setFailure(kind === 'image' ? 'documents.imagePreviewError' : 'documents.mediaError')} /> :
              htmlFile && !editing ? htmlPreview :
              content?.data && kind && !isMediaPreview(kind) ? <Suspense fallback={<p role="status">{t('documents.opening')}</p>}>
                <FileFormatContent key={editorSession} kind={kind} data={content.data} name={file.name} editable={editing}
                  path={file.path} rawText={editMode === 'source'} toolbar={toolbar}
                  onDraft={value => setDraft(() => value)} onEditableData={setEditableData} />
              </Suspense> : unavailable}
          </FilePreviewBoundary>}
      </div>
    </div>
    {saveAs === 'editing' && <Dialog title={t('documents.saveAs')} className="file-preview-save-as" close={closeSaveAs}
      closeDisabled={saving} initialFocus={copyPathInput}>
      <form className="work-form" onSubmit={event => {
        event.preventDefault()
        void save(String(new FormData(event.currentTarget).get('path') ?? ''))
      }}>
        <label>{t('documents.path')}<input ref={copyPathInput} name="path" defaultValue={suggestedCopyPath(file.name)} required disabled={saving} /></label>
        {copyError && <p role="alert">{copyError}</p>}
        <div className="dialog-actions">
          <button type="button" className="chip" onClick={closeSaveAs} disabled={saving}>{t('common.cancel')}</button>
          <button type="submit" className="primary" disabled={saving}>{saving ? t('common.saving') : t('common.save')}</button>
        </div>
      </form>
    </Dialog>}
    {discard && <ConfirmAction action={{title: t('documents.discardTitle'), label: t('documents.discard'), danger: true,
      description: t('documents.discardWarning'), run: async () => {endEdit(); if(discard==='close')close()}}}
      close={() => setDiscard(undefined)} />}
  </>
}
