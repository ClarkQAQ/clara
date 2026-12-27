import { createContext, useContext } from 'react'
import { isInlinePart, legacyParts, type InlinePart } from './editor/composer-content'
import type { KnowledgeChatReference } from '../../knowledge/dock/knowledge-chat-context'
import type { Conversation } from '../../../rpc/cloud/v1/conversations_pb'

export type ComposerAttachment = {path: string; name: string; directory?: boolean; staged?: boolean; mime?: string; image?: File; failure?: string; retryFile?: File}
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
    const saved = JSON.parse(raw)
    const {parts, text, attachments, skills, knowledge, quote, knowledgeContext} = saved
    const namedPath = (item: ComposerAttachment) => typeof item?.path === 'string' && typeof item.name === 'string'
    const reference = (item: KnowledgeChatReference) => typeof item?.pageId === 'string'
    let content: InlinePart[] = []
    if (Array.isArray(parts)) {
      content = parts.filter(isInlinePart)
    } else if (!('parts' in saved) && (typeof text === 'string' || Array.isArray(skills) || Array.isArray(knowledge))) {
      content = legacyParts(
        typeof text === 'string' ? text : '',
        Array.isArray(skills) ? skills : [],
        Array.isArray(knowledge) ? knowledge : [],
      )
      if (content.every(isInlinePart) && (text === undefined || typeof text === 'string') &&
        (skills === undefined || Array.isArray(skills)) && (knowledge === undefined || Array.isArray(knowledge))) {
        const migrated = {...saved, parts: content, text: undefined, skills: undefined, knowledge: undefined}
        try { localStorage.setItem(key, JSON.stringify(migrated)) } catch { /* Keep the original draft on disk. */ }
      } else {
        content = content.filter(isInlinePart)
      }
    }
    return {
      parts: content,
      attachments: Array.isArray(attachments) ? attachments.filter(item => namedPath(item) && !item.image &&
        (item.mime === undefined || typeof item.mime === 'string') && (item.failure === undefined || typeof item.failure === 'string')) : [],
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
  retry?: {requestId: string; draftKey: string; modeKey: string; contextQueue: boolean; knowledgeContext?: KnowledgeChatReference}
  cloudCreation?: {projectId: string; fallbackTitle: string; requestId: string; conversation?: Conversation; planMode?: boolean; temporaryPersonalization?: boolean}

  constructor(private readonly key?: string) {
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
        attachments: attachments.map(({path, name, directory, staged, mime, failure}) => ({path, name, directory, staged, mime, failure})),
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
    this.cloudCreation = undefined
    this.edit({...emptyContent(), quote: undefined, knowledgeContext: undefined})
  }
}

export function createComposerDrafts(account: string) {
  const drafts = new Map<string, ComposerDraft>()
  function get(scope: string) {
    let draft = drafts.get(scope)
    if (!draft) {
      draft = new ComposerDraft('clara.composer-draft.' + account + '.' + scope)
      drafts.set(scope, draft)
    }
    return draft
  }
  return {
    home(source?: ChatSource) {
      if (!source) return get('home')
      if ('fileId' in source) return get('file:' + source.fileId)
      return get('page:' + source.pageId)
    },
    conversation: (id: string) => get('chat:' + id),
  }
}

export const ComposerDraftsContext = createContext<ReturnType<typeof createComposerDrafts> | null>(null)

export function useComposerDrafts() {
  const drafts = useContext(ComposerDraftsContext)
  if (!drafts) throw new Error('ComposerDraftsContext is missing')
  return drafts
}
