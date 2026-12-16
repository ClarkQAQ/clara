import { isConversationFile, libraryRequest } from './api'
import { checkHttpResponse, DisplayError, reasonMessage } from './errors'
import type { ComposerAttachment } from './home-composer-draft'
import { libraryFilePathID } from './library-id'

export type LibraryNode = {
  id: string
  parentId: string
  kind: string
  name: string
  title?: string
  path: string
  scope: string
  role: string
  ownerId: string
  ownerName: string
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
  packId?: string
  relativePath?: string
  spaceId?: string
  pageId?: string
  shareId?: string
}
export const unknownLibraryOwner = '未知账户'
export const nodeLabels: Record<string, string> = {
  folder: '文件夹',
  space: '空间',
  page: '页面',
  file: '文件',
  skill_pack: '技能包',
  skill: '技能',
  sticker_pack: '贴纸包',
  sticker: '贴纸',
  memory: '记忆',
  image: '图片',
  video: '视频',
  audio: '音频',
  text: '文本',
  document: '文档',
  archive: '压缩包',
}
export const librarySourceLabels: Record<string, string> = { created: '创建', uploaded: '上传', generated: '生成' }
export function libraryNodeTitle(node: Pick<LibraryNode, 'name' | 'title'>) {
  return node.title || node.name
}
export function librarySearchDescription(node: LibraryNode) {
  const path = node.role === 'owner' ? node.path : node.relativePath
  const folder = node.scope !== 'knowledge' && path?.includes('/') && path.slice(0, path.lastIndexOf('/'))
  return [nodeLabels[node.kind] || '文件', node.role !== 'owner' && node.ownerName, folder].filter(Boolean).join(' · ')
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
  return '/mnt/files/' + node.id + '/' + name
}
export function libraryAttachment(node: Pick<LibraryNode, 'id' | 'name' | 'path' | 'kind'>): Pick<ComposerAttachment, 'path' | 'name' | 'directory'> {
  const path = fileReference(node)
  return {path, name: path.split('/').at(-1) || node.name, directory: node.kind === 'folder' || undefined}
}
export function projectAttachment(file: {path: string; directory: boolean; entryId: string}): ComposerAttachment {
  const name = file.path.split('/').at(-1) || file.path
  return file.directory && file.entryId
    ? libraryAttachment({id: file.entryId, path: file.path, name, kind: 'folder'})
    : {path: file.path, name}
}
export function openLibraryFile(id: string) {
  window.dispatchEvent(new CustomEvent('clara:open-file', { detail: id }))
}
export function notifyLibraryChanged() {
  window.dispatchEvent(new Event('clara:library-changed'))
}

async function libraryPathID(path: string, signal?: AbortSignal) {
  if (isConversationFile(path)) {
    const id = libraryFilePathID(path)
    if (!id) throw new DisplayError(reasonMessage('file_path_invalid'))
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
  if (!signal?.aborted) window.dispatchEvent(new CustomEvent('clara:open-folder', { detail: id }))
}

export async function libraryTrail(id: string, signal: AbortSignal, known?: LibraryNode): Promise<LibraryNode[]> {
  const chain: LibraryNode[] = []
  const seen = new Set<string>()
  while (id && id !== 'root' && !seen.has(id)) {
    seen.add(id)
    const item = known?.id === id ? known : await libraryJSON<LibraryNode>('entry', { id, navigation: '1' }, { signal })
    chain.unshift(item)
    if (item.id === item.shareId) break
    id = item.parentId
  }
  return chain
}
