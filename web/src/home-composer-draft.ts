import { createContext, useContext } from 'react'
import type { DesktopImage, DesktopSession, DesktopWorkspaceID } from './desktop-api'
import { isInlinePart, legacyParts, type InlinePart } from './composer-content'
import type { KnowledgeChatReference } from './knowledge-chat-context'
import type { Conversation } from './rpc/cloud/v1/conversations_pb'

export type ComposerAttachment = {path: string; name: string; directory?: boolean; staged?: boolean; mime?: string; image?: File}
export type ChatSource = {fileId: string; path: string} | KnowledgeChatReference

type ComposerContent = {
  parts: InlinePart[]
  attachments: ComposerAttachment[]
  quote?: {id: string; preview: string; revision: string; question?: boolean}
  knowledgeContext?: KnowledgeChatReference
}

function emptyContent(): ComposerContent {
  return {parts: [], attachments: []}
}

function readContent(key: string): ComposerContent {
  try {
    const raw = localStorage.getItem(key)
    if (!raw) return emptyContent()
    const {parts, text, attachments, skills, knowledge, quote, knowledgeContext} = JSON.parse(raw)
    const namedPath = (item: ComposerAttachment) => typeof item?.path === 'string' && typeof item.name === 'string'
    const reference = (item: KnowledgeChatReference) => typeof item?.spaceId === 'string' && typeof item.pageId === 'string'
    return {
      parts: Array.isArray(parts) ? parts.filter(isInlinePart) : legacyParts(
        typeof text === 'string' ? text : '',
        Array.isArray(skills) ? skills.filter(namedPath) : [],
        Array.isArray(knowledge) ? knowledge.filter(item => reference(item) && typeof item.title === 'string') : [],
      ),
      attachments: Array.isArray(attachments) ? attachments.filter(item => namedPath(item) && !item.image &&
        (item.mime === undefined || typeof item.mime === 'string')) : [],
      quote: typeof quote?.id === 'string' && typeof quote.preview === 'string' && typeof quote.revision === 'string' ? quote : undefined,
      knowledgeContext: reference(knowledgeContext) ? knowledgeContext : undefined,
    }
  } catch {
    return emptyContent()
  }
}

function hasContent({parts, attachments, quote}: ComposerContent) {
  return !!(parts.length || attachments.length || quote)
}

export class ComposerDraft {
  private content: ComposerContent
  private listeners = new Set<() => void>()
  restoreFocus = false
  readonly selection: {current: {from: number; to: number} | undefined} = {current: undefined}
  readonly images = new Map<string, DesktopImage>()
  plan?: boolean
  retry?: {requestId: string; draftKey: string; modeKey: string; contextQueue: boolean; knowledgeContext?: KnowledgeChatReference}
  cloudCreation?: {projectId: string; requestId: string; conversation?: Conversation; planMode?: boolean; temporaryPersonalization?: boolean}
  localCreation?: {workspace: DesktopWorkspaceID; id: string; plan: boolean; session?: DesktopSession}

  constructor(private readonly key?: string, private readonly device = false) {
    this.content = key ? readContent(key) : emptyContent()
  }

  getSnapshot = () => this.content

  subscribe = (listener: () => void) => {
    this.listeners.add(listener)
    return () => { this.listeners.delete(listener) }
  }

  get empty() {
    return !hasContent(this.content)
  }

  edit(changes: Partial<ComposerContent>) {
    this.retry = undefined
    this.content = {...this.content, ...changes}
    if (this.empty) this.content.knowledgeContext = undefined
    if (this.key) {
      const {attachments, ...rest} = this.content
      const saved = {
        ...rest,
        attachments: this.device ? [] : attachments.map(({path, name, directory, staged, mime}) => ({path, name, directory, staged, mime})),
      }
      try {
        if (hasContent(saved)) localStorage.setItem(this.key, JSON.stringify(saved))
        else localStorage.removeItem(this.key)
      } catch { /* Keep the draft in memory when storage is unavailable. */ }
    }
    for (const listener of this.listeners) listener()
  }

  clearQuote(revision?: bigint) {
    if (this.content.quote && this.content.quote.revision !== revision?.toString()) this.edit({quote: undefined})
  }

  clear(submitted = this.content) {
    if (submitted !== this.content) return
    this.selection.current = undefined
    this.images.clear()
    this.plan = undefined
    this.cloudCreation = undefined
    this.localCreation = undefined
    this.edit({...emptyContent(), quote: undefined, knowledgeContext: undefined})
  }
}

export function createComposerDrafts(account: string) {
  const drafts = new Map<string, ComposerDraft>()
  function get(scope: string, device = false) {
    let draft = drafts.get(scope)
    if (!draft) {
      draft = new ComposerDraft('clara.composer-draft.' + account + '.' + scope, device)
      drafts.set(scope, draft)
    }
    return draft
  }
  return {
    home(source?: ChatSource) {
      if (!source) return get('home')
      if ('fileId' in source) return get('file:' + source.fileId)
      return get('space:' + source.spaceId + ':page:' + source.pageId)
    },
    conversation: (id: string) => get('chat:' + id),
    device: (id: string, session?: string) => get('device:' + id + (session ? ':session:' + session : ':home'), true),
  }
}

export const ComposerDraftsContext = createContext<ReturnType<typeof createComposerDrafts> | null>(null)

export function useComposerDrafts() {
  const drafts = useContext(ComposerDraftsContext)
  if (!drafts) throw new Error('ComposerDraftsContext is missing')
  return drafts
}
