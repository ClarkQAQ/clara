import type { DesktopImage, DesktopSession, DesktopWorkspaceID } from './desktop-api'
import type { KnowledgeSelection } from './knowledge-api'
import type { KnowledgeChatReference } from './knowledge-chat-context'
import type { Conversation } from './rpc/cloud/v1/conversations_pb'
import type { Skill } from './rpc/cloud/v1/workspace_pb'

export type ComposerAttachment = {path: string; name: string; directory?: boolean; staged?: boolean; mime?: string; image?: File}

export type HomeComposerDraft = {
  text: string
  attachments: ComposerAttachment[]
  skills: Pick<Skill, 'name' | 'path'>[]
  knowledge: KnowledgeSelection[]
  images: Map<string, DesktopImage>
  plan?: boolean
  retry?: {requestId: string; draftKey: string; modeKey: string; knowledgeContext?: KnowledgeChatReference}
  cloudCreation?: {requestId: string; conversation?: Conversation; planMode?: boolean; temporaryPersonalization?: boolean}
  localCreation?: {workspace: DesktopWorkspaceID; id: string; plan: boolean; session?: DesktopSession}
}

export function createHomeComposerDraft(): HomeComposerDraft {
  return {text: '', attachments: [], skills: [], knowledge: [], images: new Map()}
}

export function clearHomeComposerDraft(draft: HomeComposerDraft) {
  draft.text = ''
  draft.attachments = []
  draft.skills = []
  draft.knowledge = []
  draft.images.clear()
  draft.plan = undefined
  draft.retry = undefined
  draft.cloudCreation = undefined
  draft.localCreation = undefined
}
