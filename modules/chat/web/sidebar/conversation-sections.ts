import type { Conversation } from '../../../../web/src/rpc/cloud/v1/conversations_pb'
import type { SidebarGroup, SidebarSettings, SidebarState } from '../../../../web/src/rpc/cloud/v1/preferences_pb'

export type Section = 'pinned' | 'projects' | 'recent'
export type RowSection = { kind: 'pinned' } | { kind: 'recent' } | { kind: 'project'; id: string }

export function sameSection(a: RowSection, b: RowSection) {
  return a.kind === b.kind && (a.kind !== 'project' || b.kind === 'project' && a.id === b.id)
}

export function conversationSections(conversations: Conversation[], projects: SidebarState | undefined,
  settings: SidebarSettings, sections: Record<Section, boolean>, active: string, activeProject: string) {
  const groups = projects?.groups ?? []
  const groupIds = new Set(groups.map(project => project.id))
  const ordinary = conversations.filter(item => !item.clara && !item.archived)
  const ordered = [...ordinary].sort((a, b) => {
    const difference = settings.sort === 'manual' ? a.manualOrder - b.manualOrder : b.updatedAt - a.updatedAt
    return difference < 0n ? -1 : difference > 0n ? 1 : a.id.localeCompare(b.id)
  })
  const pinned = (item: Conversation) => settings.showPinned && item.pinned
  const assigned = (item: Conversation) => groupIds.has(item.groupId)
  const projectVisible = (project: SidebarGroup) =>
    project.id === activeProject || project.pinned || settings.showEmptyGroups || ordered.some(item => item.groupId === project.id)
  const pinnedProjects = settings.showGroups && settings.showPinned ? groups.filter(project => project.pinned) : []
  const shownProjects = settings.showGroups ? groups.filter(project => (!settings.showPinned || !project.pinned) && projectVisible(project)) : []
  const pinnedItems = ordered.filter(pinned)
  const recent = ordered.filter(item => {
    if (pinned(item)) return false
    const inProject = assigned(item)
    if (settings.chatType === 'ordinary' && inProject || settings.chatType === 'project' && !inProject) return false
    return !settings.showGroups || !settings.hideProjectChats || !inProject
  })
  const activeItem = ordered.find(item => item.id === active)
  const activeGroup = groups.find(project => project.id === activeItem?.groupId)
  const activeGroupVisible = activeGroup && !activeGroup.collapsed && (
    pinnedProjects.includes(activeGroup) ? sections.pinned
      : sections.projects && shownProjects.includes(activeGroup)
  )
  const selectedSection: RowSection = activeItem && pinned(activeItem) ? { kind: 'pinned' }
    : activeGroup && activeGroupVisible ? { kind: 'project', id: activeGroup.id } : { kind: 'recent' }

  function rowsFor(section: RowSection) {
    if (section.kind === 'pinned') return pinnedItems
    if (section.kind === 'recent') return recent
    return ordered.filter(item => !pinned(item) && item.groupId === section.id)
  }

  return {groups, ordinary, ordered, pinned, assigned, pinnedProjects, shownProjects, pinnedItems, recent, selectedSection, rowsFor}
}
