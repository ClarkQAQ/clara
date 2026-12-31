import { t } from '../../../web/src/shared/i18n'
import { libraryJSON, openLibraryFile, type LibraryNode } from '@clara/storage/web/library-nodes'
import { useRef } from 'react'
import { checkHttpResponse, DisplayError } from '../../../web/src/shared/errors/errors'
import { apiURL, authorizedRequest, authorizedUploadRequest } from '../../../web/src/shared/api/requests'
import { downloadResource } from '../../../web/src/shared/api/transfers'
import { useErrorReporter } from '../../../web/src/shared/errors/error-provider'
import { DownloadIcon, EditIcon } from '../../../web/src/shared/ui/openai-icons'
import type { StorageShare } from '../../../web/src/rpc/cloud/v1/account_storage_pb'
import { refreshSharedFiles } from './storage-sharing-data'
import { TooltipButton } from '../../../web/src/shared/ui/tooltip'
import { useStartUpload, useUploadBusy } from '@clara/storage/web/uploads/upload-tasks'

function downloadShared(entryId: string, path: string, name: string) {
  return downloadResource({kind:'shared',entryId,path,name})
}

export function sharedFileURL(entryId: string, path: string) {
  const url = apiURL('/storage/shared/' + encodeURIComponent(entryId))
  url.searchParams.set('path',path)
  return url
}

export function ReplaceSharedFile({entryId, path, name}: {entryId: string; path: string; name: string}) {
  const input = useRef<HTMLInputElement>(null)
  const uploadKey = `shared:${entryId}:${path}`
  const startUpload = useStartUpload()
  const working = useUploadBusy(uploadKey)

  function replace(file: File) {
    const url = sharedFileURL(entryId, path)
    let revision: string | null = null
    startUpload({file, key:uploadKey,
      run: async ({file, signal, onProgress}) => {
        if (!revision) {
          const current = await authorizedRequest(url, {method:'HEAD', signal})
          revision = checkHttpResponse(current).headers.get('ETag')
          if (!revision) throw new DisplayError(() => t('sharing.readFailed'))
        }
        const response = await authorizedUploadRequest(url, {method:'PUT', headers:{'If-Match':revision}, body:file, signal}, onProgress)
        if (response.status === 412) throw new DisplayError(() => t('sharing.replaceConflict'))
        checkHttpResponse(response, t('sharing.replaceFailed'))
      },
      onSuccess: () => refreshSharedFiles(entryId),
    })
  }

  return <>
    <TooltipButton type="button" className="icon" label={t('sharing.replace', { name })} disabled={working} onClick={() => input.current?.click()}><EditIcon /></TooltipButton>
    <input ref={input} type="file" hidden onChange={event => {
      const file = event.target.files?.[0]
      event.target.value = ''
      if (file) replace(file)
    }} />
  </>
}

export function SharedFileActions({entry}: {entry: StorageShare}) {
  const report = useErrorReporter()
  return <div className="library-row-actions">
    <button className="chip" onClick={()=>void libraryJSON<LibraryNode>('entry',{shareId:entry.entryId,relativePath:'/'}).then(n=>openLibraryFile(n.id)).catch(report)}>{t('settings.openFiles')}</button>
    {entry.role === 'editor' && <ReplaceSharedFile entryId={entry.entryId} path="/" name={entry.name} />}
    <TooltipButton type="button" className="icon" label={t('documents.downloadNamed', { name: entry.name })}
      onClick={() => void downloadShared(entry.entryId,'/',entry.name).catch(report)}><DownloadIcon /></TooltipButton>
  </div>
}
