import { completeResourceUpload, downloadResource, libraryRequest, uploadResource } from '../../shared/api/transfers'
import { DisplayError, checkHttpResponse } from '../../shared/errors/errors'
import { storageApi } from '../sharing/storage-sharing-data'

export type ManagedSkill = {
  id: string; entryId: string; name: string; title?: string; description: string; tags?: string[]
  path: string; size: number; modifiedAt: number; valid: boolean
}
export type StickerFile = {
  path: string; directory: boolean; size: number; modifiedAt: number; mime: string
}
export type SkillConflict = {conflicts: string[]; revision: string}
export type PackKind = 'skill_pack' | 'sticker_pack'
export type ResourcePack = {entryId: string; kind: PackKind; name: string; ownerName: string; role: string}
export type PackChange = {
  id: string; actorName: string; operation: string; paths: string[]; previousPaths: string[]; createdAt: number
}

export const packLabel = {skill_pack:'技能包', sticker_pack:'贴纸包'}

export function isPackKind(kind: string): kind is PackKind {
  return kind === 'skill_pack' || kind === 'sticker_pack'
}

export function canEditPack(pack: ResourcePack) {
  return pack.role === 'owner' || pack.role === 'editor'
}

export const checkLibraryResponse = checkHttpResponse

export async function listManagedSkills(entryId: string, signal?: AbortSignal) {
  const response = checkLibraryResponse(await packRequest(entryId, 'items', {path:'/'}, {signal}))
  const data: {skills: ManagedSkill[]} = await response.json()
  return data.skills ?? []
}

const pendingLibraryUploads = new WeakMap<File, {id: string; entryId: string; expiresAt: number}>()

export async function uploadLibraryZip(entryId: string, file: File, revision?: string, signal?: AbortSignal): Promise<SkillConflict | undefined> {
  const pending = pendingLibraryUploads.get(file)
  const response = revision && pending && pending.entryId === entryId && Date.now() < pending.expiresAt
    ? await completeResourceUpload(pending.id, revision, signal)
    : await uploadResource({kind:'pack_zip', name:file.name, entryId}, file, {
      revision,
      signal,
      onDirectUpload: (id, expiresAt) => pendingLibraryUploads.set(file, {id, entryId, expiresAt}),
    })
  if (response.status === 409 && response.headers.get('Content-Type')?.includes('application/json')) {
    const result: SkillConflict = await response.json()
    if (!result.revision) throw new DisplayError('内容已发生变化，请重新上传')
    return {...result, conflicts:result.conflicts ?? []}
  }
  await checkLibraryResponse(response)
  pendingLibraryUploads.delete(file)
}

export async function listStickers(entryId: string, path: string, signal?: AbortSignal) {
  const response = checkLibraryResponse(await packRequest(entryId, 'items', {path}, {signal}))
  const data: {files: StickerFile[]} = await response.json()
  return data.files ?? []
}

export function packRequest(entryId: string, resource = '', query?: Record<string, string>, options?: RequestInit) {
  return libraryRequest('packs/' + encodeURIComponent(entryId) + (resource ? '/' + resource : ''), query, options)
}

function jsonRequest(method: 'POST' | 'PATCH', data: object): RequestInit {
  return {method, headers:{'Content-Type':'application/json'}, body:JSON.stringify(data)}
}

export async function listPacks(kind: PackKind, signal: AbortSignal): Promise<ResourcePack[]> {
  const [response, shared] = await Promise.all([
    libraryRequest('packs', {kind}, {signal}).then(checkLibraryResponse),
    storageApi.listSharedStorage({}, {signal}),
  ])
  const data = await response.json() as {packs: ResourcePack[]}
  const joined = shared.entries.filter(entry => entry.kind === kind).map(entry => ({
    entryId:entry.entryId, kind, name:entry.name, ownerName:entry.ownerName, role:entry.role,
  }))
  return [...(data.packs ?? []), ...joined].sort((a, b) =>
    a.name.localeCompare(b.name, 'zh-CN') || a.ownerName.localeCompare(b.ownerName, 'zh-CN'))
}

export async function savePack(kind: PackKind, name: string, pack?: ResourcePack): Promise<ResourcePack> {
  if (pack) {
    checkLibraryResponse(await packRequest(pack.entryId, '', undefined, jsonRequest('PATCH', {name})))
    return {...pack, name}
  }
  const response = checkLibraryResponse(await libraryRequest('packs', undefined, jsonRequest('POST', {kind,name})))
  return response.json()
}

export async function listPackHistory(entryId: string, before: string, signal: AbortSignal) {
  const response = checkLibraryResponse(await packRequest(entryId, 'history', before ? {before} : undefined, {signal}))
  const {changes, nextCursor} = await response.json() as {changes: PackChange[]; nextCursor: string}
  return {items:changes ?? [], cursor:nextCursor || ''}
}

export async function downloadPack(pack: ResourcePack, ids?: string[]) {
  await downloadResource({kind:'pack_zip', entryId:pack.entryId, ids, name:(ids?.length === 1 ? ids[0] : pack.name) + '.zip'})
}
