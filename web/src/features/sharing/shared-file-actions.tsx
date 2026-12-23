import { t } from '../../shared/i18n'
import { libraryJSON, openLibraryFile, type LibraryNode } from '../library/library-nodes'
import { useRef } from 'react'
import { DisplayError } from '../../shared/errors/errors'
import { apiURL, authorizedRequest, authorizedUploadRequest } from '../../shared/api/requests'
import { downloadResource } from '../../shared/api/transfers'
import { useErrorReporter } from '../../shared/errors/error-provider'
import { checkLibraryResponse } from '../library/library-api'
import { DownloadIcon, EditIcon } from '../../shared/ui/openai-icons'
import type { StorageShare } from '../../rpc/cloud/v1/account_storage_pb'
import { refreshSharedFiles } from './storage-sharing-data'
import { TooltipButton } from '../../shared/ui/tooltip'
import { useStartUpload, useUploadBusy } from '../library/uploads/upload-tasks'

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
          revision = checkLibraryResponse(current).headers.get('ETag')
          if (!revision) throw new DisplayError(() => t('sharing.readFailed'))
        }
        const response = await authorizedUploadRequest(url, {method:'PUT', headers:{'If-Match':revision}, body:file, signal}, onProgress)
        if (response.status === 412) throw new DisplayError(() => t('sharing.replaceConflict'))
        checkLibraryResponse(response, t('sharing.replaceFailed'))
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
