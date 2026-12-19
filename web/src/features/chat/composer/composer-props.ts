import type React from 'react'
import type { MessageQueue } from '../../../rpc/cloud/v1/conversations_pb'
import type { SidebarGroup } from '../../../rpc/cloud/v1/preferences_pb'
import type { ListModelsResponse } from '../../../rpc/cloud/v1/models_pb'
import type { KnowledgeChatReference } from '../../knowledge/dock/knowledge-chat-context'
import type { ModelChoice } from './models/reasoning'
import type { ReceiptText } from '../../personal-agent/clara-receipts'
import type { ComposerCommand } from './actions/composer-actions'
import type { ComposerDraft } from './home-composer-draft'
import type { DraftActions } from '../messages/reply-controls'
import type { ComposerSubmission } from './composer-submission'
import type { ErrorHandler } from '../../../shared/errors/error-handler'

export type ComposerPlanMode = {
  enabled?: boolean
  toggle: (enabled: boolean) => void
  disabled?: boolean
  canPause?: boolean
}

export type ComposerProps = {
  personal?: boolean
  draftActions?: React.Ref<DraftActions | null>
  conversationId?: string
  queue?: MessageQueue
  setQueue?: (queue: MessageQueue) => void
  contextUsageRevision?: string
  queueReceipt?: (id: string) => ReceiptText | undefined
  onSend: (text: string, paths: string[], requestId: string, options: ComposerSubmission) => Promise<void>
  busy?: boolean
  placeholder: string
  stop?: () => Promise<void>
  stopLabel?: string
  stopping?: boolean
  sleeping?: boolean
  allowFollowups?: boolean
  forceQueue?: boolean
  catalog?: ListModelsResponse
  choice: ModelChoice
  changeModel: (choice: ModelChoice) => Promise<void>
  refreshCatalog: () => void
  report: ErrorHandler
  plan?: ComposerPlanMode
  commands?: readonly ComposerCommand[]
  openChatSearch: () => void
  planPrompt?: React.ReactNode
  focusRequest?: number
  compact?: boolean
  project?: SidebarGroup
  filePath?: string
  knowledgeContext?: KnowledgeChatReference
  knowledgePending?: boolean
  suspended?: boolean
  questionOpen?: boolean
  docked?: boolean
  planIconOnly?: boolean
  onInputActivity?: (active: boolean) => void
  onActionsOpenChange?: (open: boolean) => void
  pageActive?: boolean
  visible?: boolean
  timelineRevision?: bigint
  draft: ComposerDraft
}
