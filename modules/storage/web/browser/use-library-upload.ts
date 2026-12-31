import { useEffect, useEffectEvent, useState, type DragEvent } from 'react'
import { completeResourceUpload, uploadResource, uploadStatus } from '../../../../web/src/shared/api/transfers'
import { useActiveDialog, useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { checkHttpResponse, DisplayError } from '../../../../web/src/shared/errors/errors'
import { transferFiles } from '../../../../web/src/shared/lib/transfer-files'
import { t } from '../../../../web/src/shared/i18n'
import { useStartUpload } from '../uploads/upload-tasks'
import { notifyLibraryChanged, type LibraryNode } from '../library-nodes'

export function useLibraryUpload(parent: LibraryNode | undefined, restoringFolder: boolean) {
  const report = useErrorReporter()
  const dialog = useActiveDialog()
  const startUpload = useStartUpload()
  const [dragging, setDragging] = useState(false)
  const writable = !restoringFolder && (!parent || parent.role === 'owner' || parent.role === 'editor')

  function uploadFiles(files: File[]) {
    if (!writable) return
    for (const file of files) {
      const target = parent?.shareId && parent.role !== 'owner'
        ? {kind: 'shared' as const, entryId: parent.shareId, path: (parent.relativePath || '').replace(/\/$/, '') + '/' + file.name}
        : {kind: 'file' as const, path: (parent?.path || '').replace(/\/$/, '') + '/' + file.name}
      let received: string | undefined
      try {
        startUpload({
          file,
          run: async ({ signal, onProgress }) => {
            if (received) {
              onProgress('processing')
              const status = await uploadStatus(received, signal)
              const response = status.status === 202 ? await completeResourceUpload(received, undefined, signal) : status
              if (response.status === 404) throw new DisplayError(() => t('error.uploadUnconfirmed'))
              checkHttpResponse(response)
              return
            }
            checkHttpResponse(await uploadResource(target, file, {
              signal,
              onProgress,
              onDirectUpload: id => { received = id },
            }))
          },
          onSuccess: notifyLibraryChanged,
        })
      } catch (reason) {
        report(reason)
      }
    }
  }

  const paste = useEffectEvent((event: ClipboardEvent) => {
    if (!writable || dialog || event.defaultPrevented || !event.clipboardData) return
    if (document.querySelector('.shell:is([data-file-view], [data-management], .drawer-open)')) return
    if (event.target instanceof Element && event.target.closest('input, textarea, [contenteditable], [role="textbox"], dialog, .composer')) return
    const files = transferFiles(event.clipboardData)
    if (!files.length) return
    event.preventDefault()
    uploadFiles(files)
  })
  useEffect(() => {
    window.addEventListener('paste', paste)
    return () => window.removeEventListener('paste', paste)
  }, [])

  function dragOver(event: DragEvent<HTMLElement>) {
    if (!event.dataTransfer.types.includes('Files') || dialog) return
    event.preventDefault()
    event.dataTransfer.dropEffect = writable ? 'copy' : 'none'
    setDragging(writable)
  }

  return {
    writable, uploadFiles, dragging: dragging && writable && !dialog,
    dropHandlers: {
      onDragEnter: dragOver,
      onDragOver: dragOver,
      onDragLeave(event: DragEvent<HTMLElement>) {
        if (event.relatedTarget instanceof Node && event.currentTarget.contains(event.relatedTarget)) return
        setDragging(false)
      },
      onDrop(event: DragEvent<HTMLElement>) {
        setDragging(false)
        if (dialog || event.defaultPrevented) return
        const files = transferFiles(event.dataTransfer)
        if (!files.length && !event.dataTransfer.types.includes('Files')) return
        event.preventDefault()
        uploadFiles(files)
      },
    },
  }
}
