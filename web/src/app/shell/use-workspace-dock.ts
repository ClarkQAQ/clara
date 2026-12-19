import { useLayoutEffect, useMemo, useState } from 'react'
import { fileChatChoices, isKnowledgeChatCandidate, knowledgeChatChoices, type KnowledgeChatTarget } from '../../features/knowledge/dock/knowledge-chat-context'
import { useKnowledgeDockChat } from '../../features/knowledge/dock/knowledge-dock-chat'
import { useKnowledgeDockBubble } from '../../features/knowledge/dock/knowledge-dock-position'
import type { KnowledgeRoute } from '../../features/knowledge/knowledge-route'
import { useLibraryViewer, useFileConversations } from '../../features/library/viewer/use-library-viewer'
import { fileReference } from '../../features/library/library-nodes'
import type { useConversationWorkspace } from '../../features/chat/timeline/conversation-activity'
import { type ComposerDraft, useComposerDrafts, type ChatSource } from '../../features/chat/composer/home-composer-draft'
import type { Page } from './use-workspace-navigation'

export function useWorkspaceDock({accountId, page, spaceRoute, managementOpen, workspace, fullSource, temporaryDraft}: {
  accountId: string
  page: Page
  spaceRoute?: KnowledgeRoute
  managementOpen: boolean
  workspace: ReturnType<typeof useConversationWorkspace>
  fullSource?: ChatSource
  temporaryDraft?: ComposerDraft
}) {
  const {conversations, ready: workspaceReady} = workspace
  const drafts = useComposerDrafts()
  const [knowledgeTarget, setKnowledgeTarget] = useState<KnowledgeChatTarget>()
  const viewer = useLibraryViewer()
  const dockSpace = page === 'spaces' && spaceRoute?.view !== 'trash' ? spaceRoute?.spaceId : undefined
  const dockTarget = dockSpace && knowledgeTarget?.spaceId === dockSpace && knowledgeTarget.pageId === spaceRoute?.pageId
    ? knowledgeTarget : undefined
  const dockKey = !managementOpen && viewer.id ? 'file:' + viewer.id : dockSpace ? 'space:' + dockSpace : ''
  const dock = !managementOpen && (!!viewer.id || !!dockTarget)
  const {chat: dockChat, update: updateDock, expand: expandDock, select: selectDock} = useKnowledgeDockChat(dockKey, viewer.id ? undefined : spaceRoute?.pageId)
  const dockBubble = useKnowledgeDockBubble(accountId, dock)
  const chatActive = (page === 'chat' || dock) && !dockBubble.minimized
  const chatOpen = dockKey ? chatActive && dockChat.expanded : page === 'chat'
  const listedDock = conversations.find(item => item.id === dockChat.selectedId)
  const dockCandidate = listedDock ?? dockChat.opening
  const dockConversation = dockCandidate && isKnowledgeChatCandidate(dockCandidate) ? dockCandidate : undefined
  const dockSource: ChatSource | undefined = viewer.id
    ? {fileId: viewer.id, path: fileReference(viewer.node ?? {id: viewer.id, name: viewer.id, path: ''})}
    : dockTarget && {spaceId: dockTarget.spaceId, pageId: dockTarget.pageId ?? ''}
  const source = dock ? dockSource : fullSource
  const filePath = source && 'fileId' in source ? source.path : undefined
  const knowledgeContext = source && 'fileId' in source ? {spaceId: '', pageId: ''} : source
  const dockPlaceholder = viewer.id ? '询问此文件…' : dockTarget?.pageId ? '处理此页面…' : '询问此空间…'
  const home = temporaryDraft && !dock ? temporaryDraft : drafts.home(source)
  const fileReferences = useFileConversations(viewer.id, dockConversation?.updatedAt)
  const dockChats = useMemo(() => viewer.id ? fileChatChoices(conversations, fileReferences.refs)
    : knowledgeChatChoices(conversations, dockSpace ?? ''), [conversations, dockSpace, viewer.id, fileReferences.refs])
  const dockChoicesReady = workspaceReady && (!viewer.id || !!fileReferences.refs || !!fileReferences.refIssue)
  const defaultDockId = home.empty ? dockChats.related[0]?.id ?? '' : ''
  useLayoutEffect(() => {
    if (!dock) return
    if (dockChat.selectedId === undefined && dockChoicesReady) {
      updateDock(value => value.selectedId === undefined ? {...value, selectedId: defaultDockId} : value)
    } else if (dockChat.selectedId && (listedDock || !dockConversation)) {
      updateDock(value => !dockConversation ? {...value, selectedId: '', opening: undefined}
        : value.opening ? {...value, opening: undefined} : value)
    }
  }, [dock, dockChat.selectedId, dockChoicesReady, defaultDockId, listedDock, dockConversation, updateDock])

  function selectDockChat(id: string) {
    if (conversations.some(item => item.id === id && isKnowledgeChatCandidate(item))) selectDock(id)
  }

  return {
    knowledgeTarget, setKnowledgeTarget, viewer, dock, dockKey, dockTarget, dockChat, dockBubble, dockConversation,
    dockSource, dockPlaceholder, dockChats, home, chatOpen, chatActive, filePath, knowledgeContext, fileReferences,
    expandDock, selectDock, updateDock, selectDockChat,
  }
}
