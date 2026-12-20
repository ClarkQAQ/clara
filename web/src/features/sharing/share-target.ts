import { Sparkles } from 'lucide-react'
import { FileIcon, FolderIcon } from '../../shared/ui/openai-icons'

export type ShareTarget = {entryId: string}
export const roleLabel: Record<string, string> = {owner: '所有者', editor: '可编辑', viewer: '可查看'}
export const shareRoles = ['viewer', 'editor']
export function storageKindLabel(kind: string) {
  if (kind === 'page') return '页面'
  if (kind === 'skill') return '技能'
  if (kind === 'memory') return '记忆'
  return kind === 'folder' ? '文件夹' : '文件'
}

export function storageKindIcon(kind: string) {
  if (kind === 'skill') return Sparkles
  if (kind === 'folder') return FolderIcon
  return FileIcon
}
