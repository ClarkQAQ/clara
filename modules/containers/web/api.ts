import { usePageChange } from '../../../web/src/shared/api/page-events'
import { api } from '../../../web/src/shared/api/api'
import { apiURL, authorizedDownloadRequest, authorizedUploadRequest } from '../../../web/src/shared/api/requests'
import type { UploadProgress } from '../../../web/src/shared/api/upload-request'
import { checkHttpResponse } from '../../../web/src/shared/errors/errors'
import { usePanel } from '../../../web/src/shared/ui/forms/panels'
import type { State } from './model'

export async function action<T = void>(admin: boolean, action: string, id = '', body: object = {}, signal?: AbortSignal): Promise<T> {
  const headers = action === 'terminal' && 'op' in body && body.op === 'close' ? {'Clara-Detach': '1'} : undefined
  const {resultJson} = await api.containerAction({admin, action, id, bodyJson: JSON.stringify(body), requestId: crypto.randomUUID()}, {signal, headers})
  return JSON.parse(resultJson || 'null')
}

export function useContainers(admin: boolean) {
  const panel = usePanel<State>(async signal => {
    const {resultJson, accounts} = await api.containerAction({admin, action: 'list'}, {signal})
    return {...JSON.parse(resultJson), accounts}
  }, String(admin))
  usePageChange(admin ? ['containers', 'admin-accounts', 'profile'] : 'containers', () => void panel.refresh(true))
  return panel
}

function transferURL(admin: boolean, action: string, id: string, extra: Record<string, string>) {
  const url = apiURL('/containers/transfer')
  url.search = new URLSearchParams({admin: String(admin), action, id, ...extra}).toString()
  return url
}

export async function upload(admin: boolean, action: 'loadImage' | 'loadArtifact' | 'upload', id: string,
  params: Record<string, string>, file: File, progress: UploadProgress, signal: AbortSignal) {
  const url = transferURL(admin, action, id, params)
  checkHttpResponse(await authorizedUploadRequest(url, {method: 'POST', body: file, signal}, progress))
}

type SavePicker = (options: {suggestedName: string}) => Promise<FileSystemFileHandle>

export async function download(admin: boolean, action: 'image' | 'artifact' | 'download', id: string, name: string, path = '') {
  const picker = (window as Window & {showSaveFilePicker?: SavePicker}).showSaveFilePicker
  const handle = picker && await picker.call(window, {suggestedName: name})
  const response = checkHttpResponse(await authorizedDownloadRequest(transferURL(admin, action, id, {path}), {}))
  if (handle && response.body) {
    await response.body.pipeTo(await handle.createWritable())
    return
  }
  const link = document.createElement('a')
  link.href = URL.createObjectURL(await response.blob())
  link.download = name
  link.click()
  window.setTimeout(() => URL.revokeObjectURL(link.href), 60000)
}
