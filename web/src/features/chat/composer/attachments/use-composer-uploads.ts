import React, { useLayoutEffect, useState } from 'react'
import { discardConversationUpload, uploadChatFile } from '../../../../shared/api/transfers'
import { DisplayError, errorMessage } from '../../../../shared/errors/errors'
import { composerAttachmentKind, composerAttachmentName, composerLibraryBatch } from './composer-attachments'
import { prepareImageUpload } from '../../../library/uploads/image-upload'
import type { ComposerAttachment } from '../home-composer-draft'
import type { useComposerInput } from '../editor/use-composer-input'
import type { ComposerProps } from '../composer-props'

export type ComposerUploadRequest = {controller: AbortController; files: Map<string, 'queued' | 'active' | 'removed'>}

export function useComposerUploads({draft: composerDraft, report}: ComposerProps,
  controls: ReturnType<typeof useComposerInput>, attachments: ComposerAttachment[], canEditAttachments: () => boolean,
  uploadRequest: React.RefObject<ComposerUploadRequest | null>, sendLock: React.RefObject<boolean>,
  actionLock: React.RefObject<boolean>) {
  const {input, composer, addMenu, closeActions} = controls
  const [uploading, setUploading] = useState(false)
  const [pendingUploads, setPendingUploads] = useState<ComposerAttachment[]>([])
  useLayoutEffect(() => () => uploadRequest.current?.controller.abort(), [])

  function addLibraryFiles(files: ComposerAttachment[]) {
    if (!canEditAttachments() || uploading || uploadRequest.current || sendLock.current || actionLock.current) return
    const accepted = composerLibraryBatch(files, attachments)
    if (!accepted.length) return
    composerDraft.edit({attachments: [...attachments, ...accepted]})
  }
  function removeAttachment(file: ComposerAttachment, button?: HTMLButtonElement) {
    if (button?.matches(':focus-visible') && composer.current) {
      const buttons = Array.from(composer.current.querySelectorAll<HTMLButtonElement>('.composer-file-remove:enabled'))
      const index = buttons.indexOf(button)
      const next = buttons[index + 1] ?? buttons[index - 1] ?? input.current
      next?.focus()
    }
    const files = uploadRequest.current?.files
    const status = files?.get(file.path)
    if (status) {
      if (status === 'queued') files?.delete(file.path)
      if (status === 'active') files?.set(file.path, 'removed')
      setPendingUploads(items => items.filter(item => item.path !== file.path))
      return
    }
    composerDraft.edit({attachments: attachments.filter(item => item.path !== file.path)})
    if (file.staged) void discardConversationUpload(file.path).catch(report)
  }
  async function addFiles(files: File[], keepActionsOpen = false) {
    if (!files.length || !canEditAttachments() || sendLock.current || actionLock.current) return
    if (uploading || uploadRequest.current) {
      report(new DisplayError('附件正在上传，请稍后再添加'))
      return
    }
    const uploads = files.map(file => {
      const name = composerAttachmentName(file)
      const directory = 'pending:'+crypto.randomUUID()
      const attachment: ComposerAttachment = {
        name, path: `${directory}/${name}`, staged: true, mime: file.type,
        image: composerAttachmentKind(name, file.type) === 'image' ? file : undefined,
      }
      return {file, attachment}
    })
    const request: ComposerUploadRequest = {controller: new AbortController(), files: new Map()}
    const {signal} = request.controller
    uploadRequest.current = request
    if (addMenu && !keepActionsOpen) closeActions()
    uploads.forEach(({attachment}) => request.files.set(attachment.path, 'queued'))
    setPendingUploads(uploads.map(({attachment}) => attachment))
    setUploading(true)
    try {
      for (const {file, attachment} of uploads) {
        if (signal.aborted) break
        const {name, path: pendingPath} = attachment
        if (!request.files.has(pendingPath)) continue
        request.files.set(pendingPath, 'active')
        let stagedPath = ''
        try {
          const prepared = await prepareImageUpload(file, 'cloud-chat', signal)
          if (signal.aborted || request.files.get(pendingPath) === 'removed') continue
          const uploadName = composerAttachmentName(prepared)

          stagedPath = (await uploadChatFile(prepared, signal)).path
          if (signal.aborted || request.files.get(pendingPath) === 'removed') continue
          const uploaded: ComposerAttachment = {
            name: uploadName, path: stagedPath, staged: true, mime: prepared.type,
            image: composerAttachmentKind(uploadName, prepared.type) === 'image' ? prepared : undefined,
          }
          composerDraft.edit({attachments: [...composerDraft.getSnapshot().attachments, uploaded]})
        } catch (reason) {
          if (!signal.aborted && request.files.get(pendingPath) !== 'removed') {
            report(new DisplayError(`无法上传「${name}」。${errorMessage(reason) || '请重试'}`))
          }
        } finally {
          if (stagedPath && (request.files.get(pendingPath) === 'removed' || signal.aborted)) {
            void discardConversationUpload(stagedPath).catch(reason => {if (!signal.aborted) report(reason)})
          }
          request.files.delete(pendingPath)
          if (!signal.aborted) setPendingUploads(items => items.filter(item => item.path !== pendingPath))
        }
      }
    } finally {
      uploadRequest.current = null
      if (!signal.aborted) setUploading(false)
    }
  }

  return {uploading, pendingUploads, addLibraryFiles, removeAttachment, addFiles}
}
