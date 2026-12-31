import { t } from '../../../../../web/src/shared/i18n'
import React, { useLayoutEffect, useState } from 'react'
import { discardConversationUpload, uploadChatFile } from '../../../../../web/src/shared/api/transfers'
import { DisplayError, errorMessage } from '../../../../../web/src/shared/errors/errors'
import { composerAttachmentKind, composerAttachmentName, composerLibraryBatch } from './composer-attachments'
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
      if (file.failure) composerDraft.edit({attachments: attachments.filter(item => item.path !== file.path)})
      setPendingUploads(items => items.filter(item => item.path !== file.path))
      return
    }
    composerDraft.edit({attachments: attachments.filter(item => item.path !== file.path)})
    if (file.staged && !file.failure) void discardConversationUpload(file.path).catch(report)
  }
  function retryUpload(file: ComposerAttachment) {
    if (file.retryFile) {
      void addFiles([file.retryFile], false, file.path)
      return
    }
    // A restored draft retains the failed entry, but browsers do not restore File objects.
    const picker = document.createElement('input')
    picker.type = 'file'
    picker.onchange = () => {
      const selected = picker.files?.[0]
      if (selected && composerDraft.getSnapshot().attachments.includes(file)) void addFiles([selected], false, file.path)
    }
    picker.click()
  }

  async function addFiles(files: File[], keepActionsOpen = false, retryPath?: string) {
    if (!files.length || !canEditAttachments() || sendLock.current || actionLock.current) return
    if (uploading || uploadRequest.current) {
      report(new DisplayError(() => t('chat.composer.uploadInProgress')))
      return
    }
    const uploads = files.map(file => {
      const name = composerAttachmentName(file)
      const directory = 'pending:'+crypto.randomUUID()
      const attachment: ComposerAttachment = {
        name, path: retryPath ?? `${directory}/${name}`, staged: true, mime: file.type,
        image: composerAttachmentKind(name, file.type) === 'image' ? file : undefined,
      }
      return {file, attachment}
    })
    const request: ComposerUploadRequest = {controller: new AbortController(), files: new Map()}
    const {signal} = request.controller
    uploadRequest.current = request
    if (addMenu && !keepActionsOpen) closeActions()
    uploads.forEach(({attachment}) => request.files.set(attachment.path, 'queued'))
    setPendingUploads(retryPath ? [] : uploads.map(({attachment}) => attachment))
    setUploading(true)
    try {
      for (const {file, attachment} of uploads) {
        if (signal.aborted) break
        const {path: pendingPath} = attachment
        if (!request.files.has(pendingPath)) continue
        request.files.set(pendingPath, 'active')
        let stagedPath = ''
        function save(next: ComposerAttachment) {
          const items = composerDraft.getSnapshot().attachments
          composerDraft.edit({attachments: retryPath
            ? items.map(item => item.path === retryPath ? next : item)
            : [...items, next]})
        }
        try {
          stagedPath = (await uploadChatFile(file, signal)).path
          if (signal.aborted || request.files.get(pendingPath) === 'removed') continue
          save({...attachment, path: stagedPath})
        } catch (reason) {
          if (!signal.aborted && request.files.get(pendingPath) !== 'removed') {
            save({...attachment, failure: errorMessage(reason) || t('chat.composer.failedUpload'), retryFile: file})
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

  return {uploading, pendingUploads, addLibraryFiles, removeAttachment, addFiles, retryUpload}
}
