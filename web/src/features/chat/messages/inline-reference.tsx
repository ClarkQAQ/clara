import { t } from '../../../shared/i18n'
import { createContext, useContext, useEffect, useState } from 'react'
import { Box, MessageCircle, Sparkles } from 'lucide-react'
import { api } from '../../../shared/api/api'
import { inlineLabel, type DeviceReference, type InlinePart, type InlineReferencePart } from '../composer/editor/composer-content'
import { knowledgePath, type KnowledgeRoute } from '../../knowledge/knowledge-route'
import { libraryJSON, libraryNodeTitle, openLibraryFile, type LibraryNode } from '../../library/library-nodes'
import { DesktopIcon, FileIcon, TerminalIcon } from '../../../shared/ui/openai-icons'
import type { Skill } from '../../../rpc/cloud/v1/workspace_pb'
import { deviceSettingsPath } from '../../settings/settings-route'
import { useControlTooltip } from '../../../shared/ui/tooltip'
import './inline-reference.css'

export const InlineNavigation = createContext<{
  openSpace?: (route: KnowledgeRoute) => boolean
  openChat?: (id: string) => boolean
  openDevice?: (device: DeviceReference) => void
  newTab: boolean
}>({newTab: false})

export function conversationHash(id: string) {
  return id ? '#chat=' + encodeURIComponent(id) : ''
}

export function deviceAppearance(device: DeviceReference) {
  if (device.kind === 'container') return {icon: Box, description: t('container.title')}
  return device.kind === 'ssh'
    ? {icon: TerminalIcon, description: t('chat.reference.ssh')}
    : {icon: DesktopIcon, description: t('chat.reference.local')}
}

type LegacyReference = Extract<InlineReferencePart, {case: 'skill' | 'wiki'}>

// Coalesce references mounted together when a history page is restored.
let pendingSkills: {paths: Set<string>; result: Promise<Map<string, Skill>>} | undefined

async function legacySkill(path: string) {
  if (!pendingSkills) {
    const paths = new Set<string>()
    const result = Promise.resolve().then(async () => {
      pendingSkills = undefined
      const {skills} = await api.resolveComposerReferences({skillPaths: [...paths]})
      return new Map(skills.map(skill => [skill.path, skill]))
    })
    pendingSkills = {paths, result}
  }
  pendingSkills.paths.add(path)
  return (await pendingSkills.result).get(path)
}

async function resolveLegacyReference(part: LegacyReference, signal: AbortSignal): Promise<LegacyReference | undefined> {
  if (part.case === 'wiki') {
    const {pageId} = part.value
    const node = await libraryJSON<LibraryNode>('entry', {id: pageId}, {signal})
    return {case: 'wiki', value: {...part.value, title: libraryNodeTitle(node)}}
  }
  const skill = await legacySkill(part.value.path)
  if (skill) return {case: 'skill', value: skill}
}

export function InlineReference({part, onNavigate}: {part: InlineReferencePart; onNavigate?: () => void}) {
  const {openSpace, openChat, openDevice, newTab} = useContext(InlineNavigation)
  const [legacy, setLegacy] = useState<{key: string; part: LegacyReference}>()
  const key = part.case === 'skill' && !part.value.entryId ? part.value.path
    : part.case === 'wiki' && !part.value.title ? part.value.pageId : undefined
  useEffect(() => {
    if (!key || (part.case !== 'skill' && part.case !== 'wiki')) return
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
  const device = reference.case === 'device' ? reference.value : undefined
  const appearance = device && deviceAppearance(device)
  const Icon = appearance?.icon ?? (chat ? MessageCircle : skill ? Sparkles : FileIcon)
  const description = appearance?.description || skill?.description || wiki?.description
  const tip = useControlTooltip({tooltip: description || '', side: 'above'})
  const href = device ? deviceSettingsPath(device) : chat ? '/' + conversationHash(chat.conversationId)
    : wiki ? knowledgePath(wiki) : skill?.entryId ? '/?file=' + encodeURIComponent(skill.entryId) : undefined
  return <><a className="inline-reference" data-kind={reference.case} href={href} draggable={false}
    target={newTab ? '_blank' : undefined} rel={newTab ? 'noopener' : undefined}
    aria-description={appearance?.description} aria-describedby={tip.open ? tip.id : undefined}
    onPointerEnter={description ? tip.enter : undefined} onPointerLeave={tip.leave} onPointerDown={tip.hide}
    onFocus={event => {if (description && event.currentTarget.matches(':focus-visible')) tip.show(event.currentTarget)}}
    onBlur={tip.hide}
    onClick={event => {
      tip.hide()
      if (newTab || event.ctrlKey || event.metaKey || event.altKey || event.shiftKey || event.button !== 0) return
      if (chat && openChat) {
        event.preventDefault()
        if (openChat(chat.conversationId)) onNavigate?.()
      } else if (device && openDevice) {
        event.preventDefault()
        onNavigate?.()
        openDevice(device)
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
