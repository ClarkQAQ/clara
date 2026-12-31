import type { KnowledgeChatReference } from '@clara/knowledge/web/dock/knowledge-chat-context'
import type { composerContent } from './editor/composer-content'

export type ComposerSubmission = {
  mode: string
  queueAction?: string
  queueVersion?: bigint
  draft?: string
  composerContent?: ReturnType<typeof composerContent>
  knowledgeContext?: KnowledgeChatReference
  replyTo?: string
  withdrawnMessageId?: string
}
