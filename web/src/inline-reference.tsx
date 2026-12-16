import { createContext, useContext, useEffect, useState } from 'react'
import { MessageCircle, Sparkles } from 'lucide-react'
import { api } from './api'
import { inlineLabel, type InlinePart, type InlineReferencePart } from './composer-content'
import { knowledgePath, type KnowledgeRoute } from './knowledge-route'
import { libraryJSON, libraryNodeTitle, openLibraryFile, type LibraryNode } from './library-nodes'
import { FileIcon, StackIcon } from './openai-icons'
import { useControlTooltip } from './tooltip'
import './inline-reference.css'

export const InlineNavigation = createContext<{
  openSpace?: (route: KnowledgeRoute) => boolean
  openChat?: (id: string) => boolean
  newTab: boolean
}>({newTab: false})

export function conversationHash(id: string) {
  return id ? '#chat=' + encodeURIComponent(id) : ''
}

type LegacyReference = Exclude<InlineReferencePart, {case: 'chat'}>

async function resolveLegacyReference(part: LegacyReference, signal: AbortSignal): Promise<LegacyReference | undefined> {
  if (part.case === 'wiki') {
    const {spaceId, pageId} = part.value
    const node = await libraryJSON<LibraryNode>('entry', {spaceId, pageId, navigation: '1'}, {signal})
    return {case: 'wiki', value: {...part.value, title: libraryNodeTitle(node)}}
  }
  for await (const batch of api.listSkills({}, {signal})) {
    const skill = batch.skills.find(item => item.path === part.value.path)
    if (skill) return {case: 'skill', value: skill}
  }
}

export function InlineReference({part, onNavigate}: {part: InlineReferencePart; onNavigate?: () => void}) {
  const {openSpace, openChat, newTab} = useContext(InlineNavigation)
  const [legacy, setLegacy] = useState<{key: string; part: LegacyReference}>()
  const key = part.case === 'skill' && !part.value.entryId ? part.value.path
    : part.case === 'wiki' && !part.value.title ? part.value.spaceId + '/' + part.value.pageId : undefined
  useEffect(() => {
    if (!key || part.case === 'chat') return
    const controller = new AbortController()
    resolveLegacyReference(part, controller.signal).then(result => {
      if (!controller.signal.aborted && result) setLegacy({key, part: result})
    }).catch(() => {})
    return () => controller.abort()
  }, [key])
  const reference = key && legacy?.key === key ? legacy.part : part
  const skill = reference.case === 'skill' ? reference.value : undefined
  const wiki = reference.case === 'wiki' ? reference.value : undefined
  const chat = reference.case === 'chat' ? reference.value : undefined
  const Icon = chat ? MessageCircle : skill ? Sparkles : wiki?.pageId ? FileIcon : StackIcon
  const description = skill?.description || skill?.packName || wiki?.description || wiki?.spaceName
  const tip = useControlTooltip({tooltip: description || '', side: 'above'})
  const href = chat ? '/' + conversationHash(chat.conversationId)
    : wiki ? knowledgePath(wiki) : skill?.entryId ? '/?file=' + encodeURIComponent(skill.entryId) : undefined
  return <><a className="inline-reference" data-kind={reference.case} href={href} draggable={false}
    target={newTab ? '_blank' : undefined} rel={newTab ? 'noopener' : undefined}
    aria-describedby={tip.open ? tip.id : undefined}
    onPointerEnter={description ? tip.enter : undefined} onPointerLeave={tip.leave} onPointerDown={tip.hide}
    onFocus={event => {if (description && event.currentTarget.matches(':focus-visible')) tip.show(event.currentTarget)}}
    onBlur={tip.hide}
    onClick={event => {
      tip.hide()
      if (newTab || event.ctrlKey || event.metaKey || event.altKey || event.shiftKey || event.button !== 0) return
      if (chat && openChat) {
        event.preventDefault()
        if (openChat(chat.conversationId)) onNavigate?.()
      } else if (wiki && openSpace) {
        event.preventDefault()
        if (openSpace(wiki)) onNavigate?.()
      } else if (skill?.entryId) {
        event.preventDefault()
        onNavigate?.()
        openLibraryFile(skill.entryId)
      }
    }}><Icon aria-hidden="true" />{inlineLabel(reference)}</a>{tip.popover}</>
}

export function InlineContent({parts}: {parts: InlinePart[]}) {
  return parts.map((part, index) => part.case === 'text' ? part.value : <InlineReference key={index} part={part} />)
}
