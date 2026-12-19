import type { KnowledgeSelection } from '../../../knowledge/knowledge-api'
import type { ComposerChat, ComposerContent, QueuedMessage } from '../../../../rpc/cloud/v1/conversations_pb'
import type { ComposerDevice, Skill } from '../../../../rpc/cloud/v1/workspace_pb'

export type SkillReference = Pick<Skill, 'name' | 'path'> & Partial<Pick<Skill, 'entryId' | 'description' | 'packName'>>
export type ChatReference = Pick<ComposerChat, 'conversationId' | 'title'>
export type DeviceReference = Pick<ComposerDevice, 'kind' | 'id' | 'name'>
export type InlineReferencePart =
  | {case: 'skill'; value: SkillReference}
  | {case: 'wiki'; value: KnowledgeSelection}
  | {case: 'chat'; value: ChatReference}
  | {case: 'device'; value: DeviceReference}
export type InlinePart = {case: 'text'; value: string} | InlineReferencePart

export function isInlinePart(part: unknown): part is InlinePart {
  if (!part || typeof part !== 'object' || !('case' in part) || !('value' in part)) return false
  const {value} = part
  if (part.case === 'text') return typeof value === 'string'
  if (!value || typeof value !== 'object') return false
  if (part.case === 'chat') return 'conversationId' in value && typeof value.conversationId === 'string' &&
    'title' in value && typeof value.title === 'string'
  if (part.case === 'device') return 'kind' in value && (value.kind === 'ssh' || value.kind === 'desktop') &&
    'id' in value && typeof value.id === 'string' && 'name' in value && typeof value.name === 'string'
  if ('description' in value && typeof value.description !== 'string') return false
  if (part.case === 'skill') return 'path' in value && typeof value.path === 'string' &&
    'name' in value && typeof value.name === 'string' && (!('entryId' in value) || typeof value.entryId === 'string') &&
    (!('packName' in value) || typeof value.packName === 'string')
  return part.case === 'wiki' && 'spaceId' in value && typeof value.spaceId === 'string' &&
    'pageId' in value && typeof value.pageId === 'string' && 'title' in value && typeof value.title === 'string' &&
    (!('spaceName' in value) || typeof value.spaceName === 'string')
}

export function inlineLabel(part: InlinePart): string {
  if (part.case === 'text') return part.value
  if (part.case === 'skill' || part.case === 'device') return part.value.name
  if (part.case === 'chat') return part.value.title
  return part.value.title || (part.value.pageId ? 'Wiki 页面' : 'Wiki 空间')
}

export function inlineText(parts: readonly InlinePart[]) {
  return parts.map(inlineLabel).join('')
}

export function textParts(text: string): InlinePart[] {
  return text ? [{case: 'text', value: text}] : []
}

export function legacyParts(text: string, skills: SkillReference[], knowledge: KnowledgeSelection[]): InlinePart[] {
  return [
    ...skills.map(value => ({case: 'skill' as const, value})),
    ...knowledge.map(value => ({case: 'wiki' as const, value})),
    ...textParts(text),
  ]
}

export function skillPart({name, path, entryId, description, packName}: SkillReference): InlineReferencePart {
  return {case: 'skill', value: {name, path, entryId, description, packName}}
}

export function readParts(content: ComposerContent): InlinePart[] {
  const result: InlinePart[] = []
  for (const {value} of content.parts) {
    if (value.case === 'skill') result.push(skillPart(value.value))
    else if (value.case === 'chat') {
      const {conversationId, title} = value.value
      result.push({case: 'chat', value: {conversationId, title}})
    } else if (value.case === 'device') {
      const {kind, id, name} = value.value
      result.push({case: 'device', value: {kind, id, name}})
    } else if (value.case === 'wiki') {
      const {spaceId, pageId, title, spaceName, description} = value.value
      result.push({case: 'wiki', value: {spaceId, pageId, title, spaceName, description}})
    } else if (value.case === 'text') result.push(value)
  }
  return result
}

export function queueParts(item: QueuedMessage) {
  if (item.composerContent) return readParts(item.composerContent)
  return legacyParts(item.draft, item.skills, item.knowledgeReferences.map(({spaceId, pageId}) => ({spaceId, pageId, title: ''})))
}

export function composerContent(parts: readonly InlinePart[]) {
  return {parts: parts.map(value => ({
    value: value.case === 'wiki' && !value.value.title
      ? {case: 'wiki' as const, value: {...value.value, title: inlineLabel(value)}} : value,
  }))}
}

export function referenceError(parts: readonly InlinePart[]) {
  const skills = new Set<string>()
  const wiki = new Set<string>()
  for (const part of parts) {
    if (part.case === 'skill') skills.add(part.value.path)
    if (part.case === 'wiki') wiki.add(part.value.spaceId + '/' + part.value.pageId)
  }
  if (wiki.size > 10) return '每条消息最多引用 10 个 Wiki 页面或空间。'
  if (skills.size > 100) return '每条消息最多引用 100 个技能。'
}
