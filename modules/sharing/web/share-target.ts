import { t } from '../../../web/src/shared/i18n'
import { Sparkles } from 'lucide-react'
import { FileIcon, FolderIcon } from '../../../web/src/shared/ui/openai-icons'
import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ShareTargetSchema } from '../../../web/src/rpc/cloud/v1/sharing_pb'

export type ShareTarget = MessageInitShape<typeof ShareTargetSchema>
export const roleLabel: Record<string, string> = {get owner() { return t('library.owner') }, get editor() { return t('sharing.editor') }, get viewer() { return t('sharing.viewer') }}
export const shareRoles = ['viewer', 'editor']
export function storageKindLabel(kind: string) {
  if (kind === 'page') return t('knowledge.page')
  if (kind === 'skill') return t('knowledge.skill')
  if (kind === 'memory') return t('knowledge.memory')
  return kind === 'folder' ? t('documents.folder') : t('documents.file')
}

export function storageKindIcon(kind: string) {
  if (kind === 'skill') return Sparkles
  if (kind === 'folder') return FolderIcon
  return FileIcon
}
