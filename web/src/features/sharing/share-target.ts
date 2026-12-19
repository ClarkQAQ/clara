import { Sparkles, Sticker } from 'lucide-react'
import { isPackKind, packLabel } from '../library/library-api'
import { FileIcon, FolderIcon } from '../../shared/ui/openai-icons'

export type ShareTarget = {entryId: string} | {spaceId: string}
export const roleLabel: Record<string, string> = {owner: '所有者', editor: '可编辑', viewer: '可查看'}
export const shareRoles = ['viewer', 'editor']
export function storageKindLabel(kind: string) {
  if (isPackKind(kind)) return packLabel[kind]
  return kind === 'folder' ? '文件夹' : '文件'
}

export function storageKindIcon(kind: string) {
  if (kind === 'skill_pack') return Sparkles
  if (kind === 'sticker_pack') return Sticker
  if (kind === 'folder') return FolderIcon
  return FileIcon
}
