import { completeResourceUpload, downloadResource, libraryRequest, uploadResource } from './api'

export type ManagedSkill = {
  id: string; entryId: string; name: string; description: string; path: string; size: number; modifiedAt: number; valid: boolean
}
export type StickerFile = {
  path: string; directory: boolean; size: number; modifiedAt: number; mime: string
}
export type SkillConflict = {conflicts: string[]; revision: string}

export async function checkLibraryResponse(response: Response) {
  if (response.ok) return response
  if (response.status === 401) throw new Error('登录信息无效或已过期')
  if (response.status >= 500 && response.status !== 507) throw new Error('服务暂时异常，请稍后重试')
  throw new Error((await response.text()).trim() || '请求失败，请重试')
}

export async function listManagedSkills(signal?: AbortSignal) {
  const response = await checkLibraryResponse(await libraryRequest('skills', undefined, {signal}))
  const data: {skills: ManagedSkill[]} = await response.json()
  return data.skills ?? []
}

const pendingSkillUploads = new WeakMap<File, {id: string; expiresAt: number}>()

export async function uploadSkillZip(file: File, revision?: string): Promise<SkillConflict | undefined> {
  const pending = pendingSkillUploads.get(file)
  const response = revision && pending && Date.now() < pending.expiresAt
    ? await completeResourceUpload(pending.id, revision)
    : await uploadResource({kind:'skills_zip', name:file.name}, file, {
      revision,
      onDirectUpload: (id, expiresAt) => pendingSkillUploads.set(file, {id, expiresAt}),
    })
  if (response.status === 409) {
    const result: SkillConflict = await response.json()
    if (!result.revision) throw new Error('技能已发生变化，请重新上传')
    return {...result, conflicts:result.conflicts ?? []}
  }
  await checkLibraryResponse(response)
  pendingSkillUploads.delete(file)
}

export async function downloadSkills(ids: string[]) {
  await downloadResource({kind:'skills_zip', ids, name:(ids.length === 1 ? ids[0] : 'skills') + '.zip'})
}

export async function listStickers(path: string, signal?: AbortSignal) {
  const response = await checkLibraryResponse(await libraryRequest('stickers', {path}, {signal}))
  const data: {files: StickerFile[]} = await response.json()
  return data.files ?? []
}
