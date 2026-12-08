import { completeResourceUpload, downloadResource, libraryRequest, uploadResource } from './api'
import { DisplayError, checkHttpResponse } from './errors'

export type ManagedSkill = {
  id: string; entryId: string; name: string; description: string; path: string; size: number; modifiedAt: number; valid: boolean
}
export type StickerFile = {
  path: string; directory: boolean; size: number; modifiedAt: number; mime: string
}
export type SkillConflict = {conflicts: string[]; revision: string}
export type PackKind = 'skill_pack' | 'sticker_pack'
export type ResourcePack = {entryId: string; kind: PackKind; name: string; role: string}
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

export async function listManagedSkills(signal?: AbortSignal, entryId?: string) {
  const response = checkLibraryResponse(await (entryId
    ? packRequest(entryId, 'items', {path:'/'}, {signal})
    : libraryRequest('skills', undefined, {signal})))
  const data: {skills: ManagedSkill[]} = await response.json()
  return data.skills ?? []
}

const pendingLibraryUploads = new WeakMap<File, {id: string; entryId?: string; expiresAt: number}>()

export async function uploadLibraryZip(file: File, revision?: string, entryId?: string, signal?: AbortSignal): Promise<SkillConflict | undefined> {
  const pending = pendingLibraryUploads.get(file)
  const response = revision && pending && pending.entryId === entryId && Date.now() < pending.expiresAt
    ? await completeResourceUpload(pending.id, revision, signal)
    : await uploadResource({kind:entryId ? 'pack_zip' : 'skills_zip', name:file.name, entryId}, file, {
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

export async function downloadSkills(ids: string[], pack?: ResourcePack) {
  if (pack) return downloadPack(pack, ids)
  await downloadResource({kind:'skills_zip', ids, name:(ids.length === 1 ? ids[0] : 'skills') + '.zip'})
}

export async function listStickers(path: string, signal?: AbortSignal, entryId?: string) {
  const response = checkLibraryResponse(await (entryId
    ? packRequest(entryId, 'items', {path}, {signal})
    : libraryRequest('stickers', {path}, {signal})))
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
  const response = checkLibraryResponse(await libraryRequest('packs', {kind}, {signal}))
  const data = await response.json() as {packs: ResourcePack[]}
  return data.packs ?? []
}

export async function savePack(kind: PackKind, name: string, pack?: ResourcePack): Promise<ResourcePack> {
  if (pack) {
    checkLibraryResponse(await packRequest(pack.entryId, '', undefined, jsonRequest('PATCH', {name})))
    return {...pack, name}
  }
  const response = checkLibraryResponse(await libraryRequest('packs', undefined, jsonRequest('POST', {kind,name})))
  return response.json()
}

export async function transferToPack(entryId: string, paths: string[], move: boolean) {
  checkLibraryResponse(await packRequest(entryId, 'transfer', undefined, jsonRequest('POST', {paths,move})))
}

export async function listPackHistory(entryId: string, before: string, signal: AbortSignal) {
  const response = checkLibraryResponse(await packRequest(entryId, 'history', before ? {before} : undefined, {signal}))
  const {changes, nextCursor} = await response.json() as {changes: PackChange[]; nextCursor: string}
  return {items:changes ?? [], cursor:nextCursor || ''}
}

export async function downloadPack(pack: ResourcePack, ids?: string[]) {
  await downloadResource({kind:'pack_zip', entryId:pack.entryId, ids, name:(ids?.length === 1 ? ids[0] : pack.name) + '.zip'})
}
