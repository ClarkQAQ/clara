import { t } from '../../../web/src/shared/i18n'
import { isConversationFile, libraryRequest, type FilePreviewGrant, type ImagePreview } from '../../../web/src/shared/api/transfers'
import { checkHttpResponse, DisplayError } from '../../../web/src/shared/errors/errors'
import { libraryFilePathID } from './library-id'

export type LibraryNode = ImagePreview & {
  id: string
  parentId: string
  kind: string
  name: string
  title?: string
  description?: string
  imageRevision?: string
  path: string
  scope: string
  role: string
  ownerId: string
  ownerName: string
  creatorId: string
  creatorName: string
  sharing?: 'outgoing' | 'incoming'
  createdAt: number
  modifiedAt: number
  size: number
  mime: string
  favorite: boolean
  source: string
  canEditContent: boolean
  canRemoveShare?: boolean
  shareTargetId?: string
  hidden?: boolean
  relativePath?: string
  pageId?: string
  shareId?: string
}
export const nodeLabels: Record<string, string> = {
  get folder() { return t('documents.folder') },
  get page() { return t('knowledge.page') },
  get file() { return t('documents.file') },
  get skill() { return t('knowledge.skill') },
  get memory() { return t('knowledge.memory') },
  get image() { return t('documents.image') },
  get video() { return t('documents.video') },
  get audio() { return t('documents.audio') },
  get text() { return t('documents.text') },
  get document() { return t('documents.document') },
  get archive() { return t('library.archive') },
}
export const librarySourceLabels: Record<string, string> = {
  get created() { return t('library.created') },
  get uploaded() { return t('library.uploaded') },
  get generated() { return t('library.generated') },
}
export function libraryNodeTitle(node: Pick<LibraryNode, 'name' | 'title'>) {
  return node.title || node.name
}
export function libraryCreatorLabel(node: LibraryNode) {
  const name = node.creatorId ? node.creatorName : node.ownerName
  return name || t('library.unknownOwner')
}
export function librarySearchDescription(node: LibraryNode) {
  const path = node.role === 'owner' ? node.path : node.relativePath
  const folder = path?.includes('/') && path.slice(0, path.lastIndexOf('/'))
  return [nodeLabels[node.kind] || t('documents.file'), libraryCreatorLabel(node), folder].filter(Boolean).join(' · ')
}
export async function libraryJSON<T>(
  resource: string,
  query: Record<string, string> = {},
  options?: RequestInit
): Promise<T> {
  const response = checkHttpResponse(await libraryRequest(resource, query, options))
  return response.status === 204 ? (undefined as T) : response.json()
}
export function mutation(method: string, data: object): RequestInit {
  return { method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data) }
}
export function changeFavorite(node: LibraryNode) {
  return libraryRequest('favorite', { id: node.id }, mutation('PUT', { favorite: !node.favorite })).then(
    checkHttpResponse
  )
}
export function fileReference(node: Pick<LibraryNode, 'id' | 'name' | 'path'>) {
  const name = node.name && !node.name.includes('/') ? node.name : node.path.split('/').at(-1)
  return '/files/' + node.id + '/' + name
}
type LibraryAttachment = { path: string; name: string; directory?: boolean }

export function libraryAttachment(node: Pick<LibraryNode, 'id' | 'name' | 'path' | 'kind'>): LibraryAttachment {
  const path = fileReference(node)
  return {path, name: path.split('/').at(-1) || node.name, directory: node.kind === 'folder' || undefined}
}
export function projectAttachment(file: {path: string; directory: boolean; entryId: string}): LibraryAttachment {
  const name = file.path.split('/').at(-1) || file.path
  return file.directory && file.entryId
    ? libraryAttachment({id: file.entryId, path: file.path, name, kind: 'folder'})
    : {path: file.path, name}
}
export type LibraryFileSelection = {id: string; node?: LibraryNode; grant?: FilePreviewGrant}

export function openLibraryFile(file: string | LibraryNode, grant?: FilePreviewGrant) {
  const detail: LibraryFileSelection = typeof file === 'string' ? {id: file} : {id: file.id, node: file, grant}
  window.dispatchEvent(new CustomEvent('clara:open-file', { detail }))
}

export function openLibraryFolder(id: string) {
  window.dispatchEvent(new CustomEvent('clara:open-folder', { detail: id }))
}
export function notifyLibraryChanged() {
  window.dispatchEvent(new Event('clara:library-changed'))
}

async function libraryPathID(path: string, signal?: AbortSignal) {
  if (isConversationFile(path)) {
    const id = libraryFilePathID(path)
    if (!id) throw new DisplayError(() => t('error.reason.file_path_invalid'))
    return id
  }
  return (await libraryJSON<LibraryNode>('entry', { path }, { signal })).id
}

export async function openLibraryFilePath(path: string, signal?: AbortSignal) {
  const id = await libraryPathID(path, signal)
  if (!signal?.aborted) openLibraryFile(id)
}

export async function openLibraryFolderPath(path: string, signal?: AbortSignal) {
  const id = await libraryPathID(path, signal)
  if (!signal?.aborted) openLibraryFolder(id)
}

export async function libraryTrail(id: string, signal: AbortSignal, known?: LibraryNode): Promise<LibraryNode[]> {
  const chain: LibraryNode[] = []
  const seen = new Set<string>()
  while (id && id !== 'root' && !seen.has(id)) {
    seen.add(id)
    const item = known?.id === id ? known : await libraryJSON<LibraryNode>('entry', { id }, { signal })
    chain.unshift(item)
    if (item.id === item.shareId) break
    id = item.parentId
  }
  return chain
}
