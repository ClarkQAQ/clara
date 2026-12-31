import { useRef, useState, type DragEvent } from 'react'
import { api } from '../../../../web/src/shared/api/api'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import type { SidebarState } from '../../../../web/src/rpc/cloud/v1/preferences_pb'
import type { conversationSections, RowSection } from './conversation-sections'

type DragSource = { kind: 'project'; id: string } | { kind: 'conversation'; id: string; section: RowSection }
const dragFormat = 'application/x-clara-sidebar'

function reorder(ids: string[], item: string, before: string) {
  if (item === before) return undefined
  const ordered = ids.filter(id => id !== item)
  const index = ordered.indexOf(before)
  if (index < 0) return undefined
  ordered.splice(index, 0, item)
  return ordered.every((id, i) => id === ids[i]) ? undefined : ordered
}

export function shift(ids: string[], item: string, target: string) {
  const from = ids.indexOf(item)
  const to = ids.indexOf(target)
  if (from < 0 || to < 0) return ids
  const ordered = ids.slice()
  ordered[from] = target
  ordered[to] = item
  return ordered
}

export function useSidebarOrder(projects: SidebarState | undefined,
  {groups, ordinary, ordered, pinned}: ReturnType<typeof conversationSections>, report: (error: unknown) => void) {
  const {sidebar: settings, setSidebar} = usePreferences()
  const [writingSidebar, setWritingSidebar] = useState(false)
  const [drop, setDrop] = useState('')
  const acknowledgedVersion = useRef(0n)
  const writing = useRef(false)
  const dragging = useRef<DragSource | null>(null)
  const busy = writingSidebar || !!projects && projects.version < acknowledgedVersion.current

  async function mutate(change: (version: bigint) => Promise<{ sidebar?: SidebarState }>) {
    if (writing.current || !projects || projects.version < acknowledgedVersion.current) return
    writing.current = true
    setWritingSidebar(true)
    try {
      const result = await change(projects.version)
      if (result.sidebar && result.sidebar.version > acknowledgedVersion.current) acknowledgedVersion.current = result.sidebar.version
    } finally {
      writing.current = false
      setWritingSidebar(false)
    }
  }

  async function changeSort(sort: string) {
    if (sort === settings.sort) return
    if (sort === 'manual' && !settings.manualInitialized)
      await mutate(version => api.reorderSidebar({ version, conversationIds: ordered.map(item => item.id) }))
    await setSidebar({ ...settings, sort, manualInitialized: settings.manualInitialized || sort === 'manual' })
  }

  async function move(id: string, groupId: string, conversationIds?: string[]) {
    await mutate(version => api.moveSidebarConversation({ version, id, groupId, conversationIds }))
  }

  function startDrag(event: DragEvent, source: DragSource) {
    if (busy) return
    dragging.current = source
    event.dataTransfer.setData(dragFormat, JSON.stringify(source))
    event.dataTransfer.effectAllowed = 'move'
  }

  function endDrag() {
    dragging.current = null
    setDrop('')
  }

  function allowDrop(event: DragEvent, target: string) {
    if (busy || !event.dataTransfer.types.includes(dragFormat)) return
    event.preventDefault()
    event.stopPropagation()
    event.dataTransfer.dropEffect = 'move'
    setDrop(target)
  }

  function leaveDrop(event: DragEvent) {
    if (!(event.relatedTarget instanceof Node) || !event.currentTarget.contains(event.relatedTarget)) setDrop('')
  }

  async function dropOn(event: DragEvent, section: RowSection, before?: string) {
    if (!event.dataTransfer.types.includes(dragFormat)) return
    event.preventDefault()
    event.stopPropagation()
    const source = dragging.current
    endDrag()
    if (busy || !source) return
    try {
      if (source.kind === 'project') {
        if (section.kind !== 'project') return
        const item = groups.find(project => project.id === source.id)
        const target = groups.find(project => project.id === section.id)
        if (!item || !target || item.pinned !== target.pinned) return
        const groupIds = reorder(groups.map(project => project.id), source.id, section.id)
        if (groupIds) await mutate(version => api.reorderSidebar({ version, groupIds }))
        return
      }
      const item = ordinary.find(chat => chat.id === source.id)
      if (!item || section.kind === 'pinned' && !pinned(item)) return
      const groupId = section.kind === 'project' ? section.id
        : section.kind === 'recent' && source.section.kind === 'project' ? '' : item.groupId
      const conversationIds = before && settings.sort === 'manual'
        ? reorder(ordered.map(chat => chat.id), item.id, before) : undefined
      if (groupId !== item.groupId) await move(item.id, groupId, conversationIds)
      else if (conversationIds) await mutate(version => api.reorderSidebar({ version, conversationIds }))
    } catch (reason) {
      report(reason)
    }
  }

  return {busy, mutate, move, changeSort, drop, startDrag, endDrag, allowDrop, leaveDrop, dropOn}
}
