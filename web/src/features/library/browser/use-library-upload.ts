import { completeResourceUpload, uploadResource } from '../../../shared/api/transfers'
import { checkHttpResponse } from '../../../shared/errors/errors'
import { useStartUpload } from '../uploads/upload-tasks'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { isPackKind, uploadLibraryZip } from '../library-api'
import { notifyLibraryChanged, type LibraryNode } from '../library-nodes'

export function useLibraryUpload(parent: LibraryNode | undefined, setBusy: (busy: boolean) => void, refresh: () => void) {
  const report = useErrorReporter()
  const startUpload = useStartUpload()
  return async function uploadFiles(files: File[]) {
    setBusy(true)
    try {
      for (const file of files) {
        if (parent && isPackKind(parent.kind) && /\.zip$/i.test(file.name)) {
          const conflict = await uploadLibraryZip(parent.id, file)
          if (conflict && window.confirm('压缩包内存在同名文件，要覆盖吗？'))
            await uploadLibraryZip(parent.id, file, conflict.revision)
        } else {
          const path = (parent?.path || '').replace(/\/$/, '') + '/' + file.name
          const target =
            parent?.scope === 'sticker_pack'
              ? {
                  kind: 'pack_sticker' as const,
                  entryId: parent.packId || parent.id,
                  path: (parent.relativePath || '').replace(/\/$/, '') + '/' + file.name,
                }
              : parent?.shareId && parent.role !== 'owner'
                ? {
                    kind: 'shared' as const,
                    entryId: parent.shareId || parent.id,
                    path: (parent.relativePath || '').replace(/\/$/, '') + '/' + file.name,
                  }
                : { kind: 'file' as const, path }
          let received: string | undefined
          startUpload({
            file,
            key: JSON.stringify(target),
            run: async ({ signal, onProgress }) => {
              if (received) {
                onProgress('processing')
                const response = await completeResourceUpload(received, undefined, signal)
                if (response.status !== 404) {
                  checkHttpResponse(response)
                  return
                }
                received = undefined
              }
              checkHttpResponse(
                await uploadResource(target, file, {
                  signal,
                  onProgress,
                  onDirectUpload: (id) => {
                    received = id
                  },
                })
              )
            },
            onSuccess: notifyLibraryChanged,
          })
        }
      }
    } catch (reason) {
      report(reason)
    } finally {
      refresh()
      setBusy(false)
    }
  }
}
