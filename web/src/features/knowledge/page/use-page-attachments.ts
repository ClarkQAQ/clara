import { useEffect, useEffectEvent, useLayoutEffect, useRef, useState, type RefObject } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { DisplayError, errorMessage, errorReason } from '../../../shared/errors/errors'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { imageUploadAccept, prepareImageUpload } from '../../library/uploads/image-upload'
import { knowledgeApi, uploadKnowledgeAttachment, type PageKey } from '../knowledge-api'
import type { MarkdownEditorHandle } from '../../documents/editor/markdown-editor'
import type { KnowledgeAttachment } from '../../../rpc/cloud/v1/knowledge_spaces_pb'
import { useStartUpload, useUploadBusy } from '../../library/uploads/upload-tasks'

const attachmentUploaded = 'clara:knowledge-attachment-uploaded'
type UploadedAttachment = {
  page: PageKey
  file: KnowledgeAttachment
  insertAt?: {canvas: RefObject<HTMLDivElement | null>; generation: number}
}

export function usePageAttachments({key, canvas, editor, editorGeneration, revoked, handleError, reloadAccess}: {
  key: PageKey
  canvas: RefObject<HTMLDivElement | null>
  editor: RefObject<MarkdownEditorHandle | null>
  editorGeneration: number
  revoked: boolean
  handleError: (reason: unknown) => void
  reloadAccess: (force: boolean) => Promise<void>
}) {
  const {spaceId, pageId} = key
  const [attachmentsOpen,setAttachmentsOpen] = useState(false)
  const [files,setFiles] = useState<KnowledgeAttachment[]>([])
  const [filePicker,setFilePicker] = useState(false)
  const [copyBusy,setCopyBusy] = useState(false)
  const uploader = useRef<HTMLInputElement>(null)
  const copyPending = useRef(false)
  const uploadChoice = useRef({inline:false, image:false})
  const uploadKey = `wiki:${spaceId}:${pageId}`
  const startUpload = useStartUpload()
  const uploadBusy = useUploadBusy(uploadKey)
  const report = useErrorReporter()
  const loadAttachments = useEffectEvent(async (signal: AbortSignal) => {
    const known = new Set(files.map(file => file.id))
    try {
      const {attachments} = await knowledgeApi.listAttachments(key,{signal})
      if (signal.aborted) return
      const listed = new Set(attachments.map(file => file.id))
      setFiles(previous => [...attachments,...previous.filter(file => !known.has(file.id) && !listed.has(file.id))])
    } catch (reason) {
      if (!signal.aborted) handleError(reason)
    }
  })

  useEffect(() => {
    if (!attachmentsOpen || revoked) return
    const controller = new AbortController()
    void loadAttachments(controller.signal)
    return () => controller.abort()
  }, [attachmentsOpen, revoked, spaceId, pageId])

  useLayoutEffect(() => {
    if (revoked) return
    const uploaded = (event: Event) => {
      const {page, file, insertAt} = (event as CustomEvent<UploadedAttachment>).detail
      if (page.spaceId !== spaceId || page.pageId !== pageId) return
      addAttachment(file)
      if (insertAt && insertAt.canvas === canvas && insertAt.generation === editorGeneration) {
        try {editor.current?.insertAttachment(file)} catch (reason) {report(reason)}
      }
    }
    window.addEventListener(attachmentUploaded, uploaded)
    return () => window.removeEventListener(attachmentUploaded, uploaded)
  }, [spaceId, pageId, revoked, editorGeneration, report])

  function chooseFile(inline: boolean, image = false) {
    if (copyPending.current || uploadBusy || !uploader.current) return
    uploadChoice.current = {inline, image}
    uploader.current.accept = image ? imageUploadAccept : ''
    uploader.current.click()
  }

  function addAttachment(file: KnowledgeAttachment) {
    setFiles(previous => [...previous.filter(item => item.id !== file.id),file])
  }

  function uploadAttachment(file: File) {
    if (copyPending.current || uploadBusy) return
    const {inline, image} = uploadChoice.current
    const insertAt = inline ? {canvas, generation: editorGeneration} : undefined
    let prepared: File | undefined
    startUpload({file, key: uploadKey,
      run: async ({file, signal, onProgress, id}) => {
        prepared ??= await prepareImageUpload(file, 'wiki', signal, image)
        signal.throwIfAborted()
        return uploadKnowledgeAttachment(key, prepared, {signal, onProgress, idempotencyKey:id})
      },
      onSuccess: uploaded => {
        window.dispatchEvent(new CustomEvent<UploadedAttachment>(attachmentUploaded, {detail:{page:key, file:uploaded, insertAt}}))
      },
      onError: reason => {
        if (uploader.current && ['operation_forbidden', 'resource_not_found', 'login_required'].includes(errorReason(reason))) void reloadAccess(true)
      },
    })
  }

  async function copyAttachments(paths: string[]) {
    if (copyPending.current || uploadBusy) return
    copyPending.current = true
    setCopyBusy(true)
    try {
      const failed: string[] = []
      let refreshAccess = false
      for (const sourcePath of paths) {
        try {
          addAttachment(await knowledgeApi.copyAttachment({...key,sourcePath}))
        } catch (reason) {
          const message = errorMessage(reason)
          failed.push(message ? `${sourcePath}（${message}）` : sourcePath)
          const code = ConnectError.from(reason).code
          refreshAccess ||= code === Code.PermissionDenied || code === Code.Unauthenticated
        }
      }
      if (failed.length) report(new DisplayError(`无法复制 ${failed.join('、')}`))
      if (refreshAccess) void reloadAccess(true)
    } catch (reason) {
      handleError(reason)
    } finally {
      copyPending.current = false
      setCopyBusy(false)
    }
  }

  return {
    attachmentsOpen, setAttachmentsOpen, files, filePicker, setFilePicker, uploader,
    busy: copyBusy || uploadBusy, chooseFile, uploadAttachment, copyAttachments,
  }
}
