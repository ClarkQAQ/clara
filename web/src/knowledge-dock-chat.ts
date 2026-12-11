import { useCallback, useState } from 'react'
import { createHomeComposerDraft, type HomeComposerDraft } from './home-composer-draft'
import type { Conversation } from './rpc/cloud/v1/conversations_pb'

type DockChat = {
  target: string
  pageId?: string
  selectedId?: string
  opening?: Conversation
  expanded: boolean
  draft: HomeComposerDraft
  revision: number
  plan?: boolean
  sending: boolean
}

function newDockChat(target: string, pageId: string | undefined, revision = 0): DockChat {
  return {target, pageId, expanded: false, draft: createHomeComposerDraft(), revision, sending: false}
}

export function useKnowledgeDockChat(target: string, pageId?: string) {
  const [stored, setDockChat] = useState(() => newDockChat(target, pageId))
  let chat = stored
  if (stored.target !== target || stored.pageId !== pageId) {
    chat = newDockChat(target, pageId, stored.revision + 1)
    if (stored.target === target) {
      chat = {...chat, selectedId: stored.selectedId, opening: stored.opening, expanded: stored.expanded}
    }
  }
  if (chat !== stored) setDockChat(chat)
  const {draft} = chat
  const update = useCallback((change: (chat: DockChat) => DockChat) => {
    setDockChat(current => current.draft === draft ? change(current) : current)
  }, [draft])
  const expand = useCallback((expanded: boolean) => {
    update(current => current.expanded === expanded ? current : {...current, expanded})
  }, [update])

  function select(selectedId: string, opening?: Conversation) {
    update(current => current.selectedId === selectedId && selectedId
      ? {...current, expanded: true}
      : {...newDockChat(target, pageId, current.revision + 1), selectedId, opening, expanded: !!selectedId})
  }

  return {chat, update, expand, select}
}
