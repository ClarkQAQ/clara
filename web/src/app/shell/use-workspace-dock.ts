import { t } from '../../shared/i18n'
import { api } from '../../shared/api/api'
import { useErrorReporter } from '../../shared/errors/error-provider'
import { useEffect, useLayoutEffect, useMemo, useState } from 'react'
import { recordKey, recordChatChoices, fileChatChoices, isKnowledgeChatCandidate, knowledgeChatChoices, type KnowledgeChatTarget } from '@clara/knowledge/web/dock/knowledge-chat-context'
import { useKnowledgeDockChat } from '@clara/knowledge/web/dock/knowledge-dock-chat'
import { useKnowledgeDockBubble } from '@clara/knowledge/web/dock/knowledge-dock-position'
import type { KnowledgeRoute } from '@clara/knowledge/web/knowledge-route'
import { useLibraryViewer, useFileConversations } from '@clara/storage/web/viewer/use-library-viewer'
import { fileReference } from '@clara/storage/web/library-nodes'
import type { useConversationWorkspace } from '@clara/chat/web/timeline/conversation-activity'
import { type ComposerDraft, useComposerDrafts, type ChatSource } from '@clara/chat/web/composer/home-composer-draft'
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
  const dockPage = page === 'spaces' && spaceRoute?.view !== 'trash' ? spaceRoute?.pageId : undefined
  const record = page === 'module' && !viewer.id ? knowledgeTarget?.record : undefined
  const recordID = recordKey(record)
  const related = useRecordConversations(accountId, recordID, conversations)
  const dockTarget = record ? knowledgeTarget : dockPage && knowledgeTarget?.pageId === dockPage
    ? knowledgeTarget : undefined
  const dockKey = !managementOpen && viewer.id ? 'file:' + viewer.id : recordID ? 'record:' + recordID : dockPage ? 'page:' + dockPage : ''
  const dock = !managementOpen && (!!viewer.id || !!dockTarget)
  const {chat: dockChat, update: updateDock, expand: expandDock, select: selectDock} = useKnowledgeDockChat(dockKey, viewer.id ? undefined : spaceRoute?.pageId)
  const dockBubble = useKnowledgeDockBubble(accountId, dock)
  const chatActive = (page === 'chat' || dock) && !dockBubble.minimized
  const chatOpen = dockKey ? chatActive && dockChat.expanded : page === 'chat'
  const listedDock = conversations.find(item => item.id === dockChat.selectedId)
  const dockCandidate = listedDock ?? dockChat.opening
  const dockConversation = dockCandidate && isKnowledgeChatCandidate(dockCandidate) &&
    (!record || dockTarget?.allowOtherChats || related?.has(dockCandidate.id) || dockChat.opening?.id === dockCandidate.id) ? dockCandidate : undefined
  const dockSource: ChatSource | undefined = viewer.id
    ? {fileId: viewer.id, path: fileReference(viewer.node ?? {id: viewer.id, name: viewer.id, path: ''})}
    : record ?? (dockTarget && {pageId: dockTarget.pageId ?? ''})
  const source = dock ? dockSource : fullSource
  const filePath = source && 'fileId' in source ? source.path : undefined
  const knowledgeContext = source && 'fileId' in source ? {pageId: ''} : source
  const dockPlaceholder = viewer.id ? t('app.askFile') : dockTarget?.placeholder ? dockTarget.placeholder : dockTarget?.pageId ? t('app.askPage') : t('app.askSpace')
  const home = temporaryDraft && !dock ? temporaryDraft : drafts.home(source)
  const fileReferences = useFileConversations(viewer.id, dockConversation?.updatedAt)
  const dockChats = useMemo(() => viewer.id ? fileChatChoices(conversations, fileReferences.refs)
    : record ? recordChatChoices(conversations, related ?? new Set(), dockTarget?.allowOtherChats)
      : knowledgeChatChoices(conversations, dockPage ?? ''), [conversations, dockPage, viewer.id, fileReferences.refs, record, related, dockTarget?.allowOtherChats])
  const dockChoicesReady = workspaceReady && (!record || !!related) && (!viewer.id || !!fileReferences.refs || !!fileReferences.refIssue)
  const defaultDockId = home.empty ? dockChats.related[0]?.id ?? '' : ''
  useLayoutEffect(() => {
    if (!dock) return
    if (dockChat.selectedId === undefined && dockChoicesReady) {
      updateDock(value => value.selectedId === undefined ? {...value, selectedId: defaultDockId} : value)
    } else if (dockChat.selectedId && (!record || related?.has(dockChat.selectedId) || !dockChat.opening) && (listedDock || !dockConversation)) {
      updateDock(value => !dockConversation ? {...value, selectedId: '', opening: undefined}
        : value.opening ? {...value, opening: undefined} : value)
    }
  }, [dock, dockChat.selectedId, dockChoicesReady, defaultDockId, listedDock, dockConversation, updateDock, record, related, dockChat.opening])

  function selectDockChat(id: string) {
    if (dockChats.related.some(item => item.id === id) || dockChats.recent.some(item => item.id === id)) selectDock(id)
  }

  return {
    knowledgeTarget, setKnowledgeTarget, viewer, dock, dockKey, dockTarget, dockChat, dockBubble, dockConversation,
    dockSource, dockPlaceholder, dockChats, home, chatOpen, chatActive, filePath, knowledgeContext, fileReferences,
    expandDock, selectDock, updateDock, selectDockChat,
  }
}

function useRecordConversations(account: string, key: string, conversations: readonly {id: string; updatedAt: bigint}[]) {
  const report = useErrorReporter()
  const [result, setResult] = useState<{account: string; key: string; ids: Set<string>}>()
  const revision = useMemo(() => key && conversations.map(item => item.id + ':' + item.updatedAt).join(','), [conversations, key])
  useEffect(() => {
    if (!key) return
    const controller = new AbortController()
    const {signal} = controller
    api.listConversations({record: JSON.parse(key)}, {signal}).then(response => {
      if (!signal.aborted) setResult({account, key, ids: new Set(response.conversations.map(item => item.id))})
    }).catch(error => {
      if (signal.aborted) return
      setResult({account, key, ids: new Set()})
      report(error)
    })
    return () => controller.abort()
  }, [account, key, revision, report])
  return result?.key === key && result.account === account ? result.ids : undefined
}
