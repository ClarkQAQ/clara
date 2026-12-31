import type { Conversation, ConversationActivity } from '../../../web/src/rpc/cloud/v1/conversations_pb'
import type { SidebarGroup } from '../../../web/src/rpc/cloud/v1/preferences_pb'
import type { ListModelsResponse } from '../../../web/src/rpc/cloud/v1/models_pb'
import type { MessageSpeechCache } from './messages/speech/message-speech-audio'
import type { KnowledgeChatReference } from '@clara/knowledge/web/dock/knowledge-chat-context'
import type { ModelChoice } from './composer/models/reasoning'
import type { TimelineSubscriber } from './timeline/timeline-subscription'
import type { ComposerDraft } from './composer/home-composer-draft'
import type { TimelineTitle } from './timeline/timeline-state'
import type { ErrorHandler } from '../../../web/src/shared/errors/error-handler'

export type ChatProps = {
  conversation: Conversation
  goHome: () => void
  openConversation: (id: string, opening?: Conversation) => void
  catalog?: ListModelsResponse
  refreshCatalog: () => void
  report: ErrorHandler
  openChatSearch: () => void
  choice: ModelChoice
  changeModel: (choice: ModelChoice) => Promise<void>
  modelSave?: Promise<void>
  project?: SidebarGroup
  branchSource?: Conversation
  draft: ComposerDraft
  activity?: ConversationActivity
  pendingTarget?: import('./timeline/pending-items').PendingItem
  clearTarget: () => void
  pageActive: boolean
  chatOpen: boolean
  visible: boolean
  markRead: (id: string, sequence: bigint) => () => void
  speechCache: MessageSpeechCache
  onTitle?: (id: string, value: TimelineTitle) => void
  onMissing: () => void
  claraTopbar: HTMLDivElement | null
  viewPlans?: () => void
  shareFace: boolean
  sidebarFaceVisible: boolean
  subscribeTimeline: TimelineSubscriber
  dock?: boolean
  dockPlaceholder?: string
  filePath?: string
  knowledgeContext?: KnowledgeChatReference
  knowledgePending?: boolean
  onActivity?: () => void
  onKnowledgeChange?: () => void
}
