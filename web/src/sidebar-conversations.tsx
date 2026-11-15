import { useEffect, useRef, useState, type DragEvent, type MouseEvent } from 'react'
import {
  Archive, ArrowDown, ArrowDownUp, ArrowUp, ChevronRight, Eye, Folder, GripVertical, HelpCircle, List,
  LoaderCircle, Lock, MessageCircle, MoreHorizontal, PanelLeft, Pin, PinOff, Plus,
  Settings, SlidersHorizontal, SquarePen, Trash2, Unlock,
} from 'lucide-react'
import { Code, ConnectError } from '@connectrpc/connect'
import { api } from './api'
import type { ConversationIndicator } from './conversation-activity'
import { ConfirmAction, type ConfirmActionOptions } from './dialog'
import { usePreferences } from './preferences'
import { ProjectIcon, ProjectSettingsDialog, type ProjectSettings } from './project-settings'
import { SidebarMenu, type SidebarMenuItem } from './sidebar-menu'
import { SidebarScroll } from './sidebar-scroll'
import { TooltipButton } from './tooltip'
import type { Conversation } from './rpc/clara/v1/conversations_pb'
import type { SidebarGroup, SidebarState } from './rpc/clara/v1/preferences_pb'
import './sidebar-conversations.css'

export { ProjectIcon } from './project-settings'

export const deleteConversationConfirmation = {
  title: '永久删除聊天',
  description: '这段聊天及其记录将被永久删除。',
  label: '永久删除',
  danger: true,
} satisfies Omit<ConfirmActionOptions, 'run'>

type Section = 'pinned' | 'projects' | 'recent'
const conversationStatusLabels = {unread: '有未读回复', queued: '已排队', running: '正在生成', waiting_for_input: '等待回答'}
type RowSection = { kind: 'pinned' } | { kind: 'recent' } | { kind: 'project'; id: string }
type Menu = { anchor: HTMLButtonElement } & (
  { kind: 'settings'; section: 'projects' | 'recent' } |
  { kind: 'conversation'; item: string; section: RowSection } |
  { kind: 'project'; item: string }
)
type DragSource = { kind: 'project'; id: string } | { kind: 'conversation'; id: string; section: RowSection }
const dragFormat = 'application/x-clara-sidebar'

function sameSection(a: RowSection, b: RowSection) {
  return a.kind === b.kind && (a.kind !== 'project' || b.kind === 'project' && a.id === b.id)
}

function reorder(ids: string[], item: string, before: string) {
  if (item === before) return undefined
  const ordered = ids.filter(id => id !== item)
  const index = ordered.indexOf(before)
  if (index < 0) return undefined
  ordered.splice(index, 0, item)
  return ordered.every((id, i) => id === ids[i]) ? undefined : ordered
}

function shift(ids: string[], item: string, target: string) {
  const from = ids.indexOf(item)
  const to = ids.indexOf(target)
  if (from < 0 || to < 0) return ids
  const ordered = ids.slice()
  ordered[from] = target
  ordered[to] = item
  return ordered
}

export function SidebarConversations({
  conversations, active, choose, newChat, rename, refresh, report, projects, setProjects,
  refreshProjects, activeProject, newProjectChat, activity, titlePending, visible,
}: {
  conversations: Conversation[]
  active: string
  choose: (id: string) => void
  newChat: () => void
  rename: (item: Conversation) => void
  refresh: () => Promise<void>
  report: (error: unknown) => void
  projects?: SidebarState
  setProjects: (value: SidebarState) => void
  refreshProjects: () => Promise<void>
  activeProject: string
  newProjectChat: (project: SidebarGroup) => void
  activity: ReadonlyMap<string, ConversationIndicator>
  titlePending: (id: string) => boolean
  visible: boolean
}) {
  const { sidebar: settings, setSidebar, ready } = usePreferences()
  const [menu, setMenu] = useState<Menu>()
  const [editing, setEditing] = useState<{ project?: SidebarGroup }>()
  const [confirmation, setConfirmation] = useState<ConfirmActionOptions>()
  useEffect(() => {
    if (visible) return
    setMenu(undefined)
    setEditing(undefined)
    setConfirmation(undefined)
  }, [visible])
  const [busy, setBusy] = useState(false)
  const [sections, setSections] = useState<Record<Section, boolean>>({ pinned: true, projects: true, recent: true })
  const [drop, setDrop] = useState('')
  const projectsRef = useRef(projects)
  projectsRef.current = projects
  const writing = useRef(false)
  const dragging = useRef<DragSource | null>(null)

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

  async function mutate(change: (version: bigint) => Promise<{ sidebar?: SidebarState }>, reload = false) {
    if (writing.current || !projectsRef.current) return
    writing.current = true
    setBusy(true)
    try {
      const result = await change(projectsRef.current.version)
      if (result.sidebar) {
        projectsRef.current = result.sidebar
        setProjects(result.sidebar)
      }
      if (reload) await refresh()
    } catch (reason) {
      if (ConnectError.from(reason).code === Code.Aborted)
        await Promise.allSettled([refreshProjects(), refresh()])
      throw reason
    } finally {
      writing.current = false
      setBusy(false)
    }
  }

  function closeMenu(restore = false) {
    if (restore) menu?.anchor.focus({ preventScroll: true })
    setMenu(undefined)
  }

  function run(action: () => Promise<unknown>) {
    closeMenu(true)
    void action().catch(report)
  }

  function toggleMenu(next: Menu) {
    setMenu(menu?.anchor === next.anchor ? undefined : next)
  }

  async function changeSort(sort: string) {
    if (sort === settings.sort) return
    if (sort === 'manual' && !settings.manualInitialized)
      await mutate(version => api.reorderSidebar({ version, conversationIds: ordered.map(item => item.id) }), true)
    await setSidebar({ ...settings, sort, manualInitialized: settings.manualInitialized || sort === 'manual' })
  }

  async function move(id: string, groupId: string, conversationIds?: string[]) {
    await mutate(version => api.moveSidebarConversation({ version, id, groupId, conversationIds }), true)
  }

  async function putProject(project: SidebarGroup) {
    await mutate(version => api.putSidebarGroup({ version, group: project }))
  }

  async function beginProjectChat(project: SidebarGroup) {
    if (project.collapsed) await putProject({ ...project, collapsed: false })
    setSections(previous => ({ ...previous, pinned: true, projects: true }))
    newProjectChat(project)
  }

  function confirmProjectDeletion(project: SidebarGroup) {
    setConfirmation({
      title: '删除项目',
      description: `将删除项目「${project.title}」。项目中的聊天会保留。`,
      label: '删除项目',
      danger: true,
      run: async () => {
        await mutate(version => api.deleteSidebarGroup({ id: project.id, version }))
        setEditing(undefined)
        await refresh().catch(report)
      },
    })
  }

  async function saveProject(value: ProjectSettings) {
    await mutate(version => api.putSidebarGroup({
      version, group: { id: '', collapsed: false, pinned: false, ...editing?.project, ...value },
    }))
    setEditing(undefined)
    setSections(previous => ({ ...previous, projects: true }))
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
      else if (conversationIds) await mutate(version => api.reorderSidebar({ version, conversationIds }), true)
    } catch (reason) {
      report(reason)
    }
  }

  function settingsMenu(section: 'projects' | 'recent'): SidebarMenuItem[] {
    const root: SidebarMenuItem[] = [{
      id: 'arrange', label: '整理侧边栏', icon: <PanelLeft />, items: [
        { id: 'split', label: '分项目显示', icon: <Folder />, checked: settings.showGroups,
          action: () => run(() => setSidebar({ ...settings, showGroups: true })) },
        { id: 'combined', label: '合并显示', icon: <List />, checked: !settings.showGroups,
          action: () => run(() => setSidebar({ ...settings, showGroups: false })) },
      ],
    }, {
      id: 'sort', label: section === 'projects' ? '聊天排序方式' : '排序方式', icon: <ArrowDownUp />, items: [
        { id: 'updated', label: '最近更新', checked: settings.sort !== 'manual', action: () => run(() => changeSort('updated')) },
        { id: 'manual', label: '手动排序', checked: settings.sort === 'manual', action: () => run(() => changeSort('manual')) },
      ],
    }]
    if (section === 'recent') {
      root.push({
        id: 'chat-type', label: '聊天类型', icon: <MessageCircle />,
        items: [['all', '全部聊天'], ['ordinary', '独立聊天'], ['project', '项目聊天']].map(([type, label]) => ({
          id: type, label, checked: (settings.chatType || 'all') === type,
          action: () => run(() => setSidebar({ ...settings, chatType: type })),
        })),
      })
      const display: SidebarMenuItem[] = [
        { id: 'pinned', label: '置顶分区', checked: settings.showPinned, checkbox: true,
          action: () => run(() => setSidebar({ ...settings, showPinned: !settings.showPinned })) },
      ]
      if (settings.showGroups) display.unshift(
        { id: 'project-chats', label: '项目中的聊天', icon: <Folder />, checked: !settings.hideProjectChats, checkbox: true,
          action: () => run(() => setSidebar({ ...settings, hideProjectChats: !settings.hideProjectChats })) },
        { id: 'empty-projects', label: '空项目', checked: settings.showEmptyGroups, checkbox: true,
          action: () => run(() => setSidebar({ ...settings, showEmptyGroups: !settings.showEmptyGroups })) },
      )
      root.push({ id: 'display', label: '显示', icon: <Eye />, items: display })
    }
    return root
  }

  function projectMenu(project: SidebarGroup): SidebarMenuItem[] {
    const peers = groups.filter(item => item.pinned === project.pinned)
    const index = peers.findIndex(item => item.id === project.id)
    const moveProject = (direction: number) => {
      const target = peers[index + direction]
      if (!target) return
      const groupIds = shift(groups.map(item => item.id), project.id, target.id)
      run(() => mutate(version => api.reorderSidebar({ version, groupIds })))
    }
    return [
      { id: 'pin-project', label: project.pinned ? '取消置顶项目' : '置顶项目', icon: project.pinned ? <PinOff /> : <Pin />,
        action: () => run(async () => {
          await putProject({ ...project, pinned: !project.pinned })
          if (!project.pinned) setSections(previous => ({ ...previous, pinned: true }))
        }) },
      { id: 'project-settings', label: '项目设置', icon: <Settings />, action: () => { closeMenu(true); setEditing({ project }) } },
      ...(settings.sort === 'manual' ? [
        { id: 'project-up', label: '上移项目', icon: <ArrowUp />, disabled: index === 0, action: () => moveProject(-1) },
        { id: 'project-down', label: '下移项目', icon: <ArrowDown />, disabled: index === peers.length - 1, action: () => moveProject(1) },
      ] : []),
      { id: 'delete-project', label: '删除项目', icon: <Trash2 />, danger: true, separated: true,
        action: () => {
          closeMenu(true)
          confirmProjectDeletion(project)
        } },
    ]
  }

  async function togglePin(item: Conversation) {
    await api.setConversationPresentation({ id: item.id, pinned: !item.pinned })
    await refresh()
    if (!item.pinned) setSections(previous => ({ ...previous, pinned: true }))
  }

  function conversationMenu(item: Conversation, section: RowSection): SidebarMenuItem[] {
    const peers = rowsFor(section)
    const index = peers.findIndex(peer => peer.id === item.id)
    const moveInList = (direction: number) => {
      const target = peers[index + direction]
      if (!target) return
      const conversationIds = shift(ordered.map(chat => chat.id), item.id, target.id)
      run(() => mutate(version => api.reorderSidebar({ version, conversationIds }), true))
    }
    const root: SidebarMenuItem[] = [
      { id: 'rename', label: '重命名', icon: <SquarePen />, disabled: item.locked, action: () => { closeMenu(true); rename(item) } },
      { id: 'pin', label: item.pinned ? '取消置顶' : '置顶', icon: item.pinned ? <PinOff /> : <Pin />,
        action: () => run(() => togglePin(item)) },
      { id: 'lock', label: item.locked ? '解锁聊天' : '锁定聊天', icon: item.locked ? <Unlock /> : <Lock />,
        action: () => run(async () => { await api.setConversationLocked({ id: item.id, locked: !item.locked }); await refresh() }) },
    ]
    if (settings.sort === 'manual') root.push(
      { id: 'up', label: '上移会话', icon: <ArrowUp />, disabled: index <= 0, action: () => moveInList(-1) },
      { id: 'down', label: '下移会话', icon: <ArrowDown />, disabled: index < 0 || index === peers.length - 1, action: () => moveInList(1) },
    )
    root.push(
      { id: 'archive', label: '归档', icon: <Archive />, separated: true, disabled: item.locked, action: () => run(async () => {
        await api.updateConversation({ id: item.id, archived: true })
        if (item.id === active) newChat()
        await refresh()
      }) },
      { id: 'delete', label: '删除', icon: <Trash2 />, danger: true, disabled: item.locked, action: () => {
        closeMenu(true)
        setConfirmation({
          ...deleteConversationConfirmation,
          run: async () => {
            await api.deleteConversation({ id: item.id })
            if (item.id === active) newChat()
            await refresh().catch(report)
          },
        })
      } },
    )
    if (groups.length) root.push({
      id: 'move', label: '移至项目', icon: <Folder />, separated: true, disabled: item.locked, items: [
        { id: 'unassigned', label: '无项目', checked: !assigned(item), action: () => run(() => move(item.id, '')) },
        ...groups.map(project => ({
          id: project.id, label: project.title, icon: <ProjectIcon project={project} />, checked: item.groupId === project.id,
          action: () => run(() => item.groupId === project.id ? Promise.resolve() : move(item.id, project.id)),
        })),
      ],
    })
    return root
  }

  function heading(section: Section, title: string, children?: React.ReactNode) {
    const open = sections[section]
    const menuOpen = menu?.kind === 'settings' && menu.section === section
    return <div className="nav-caption recent-heading sidebar-section-heading" data-open={menuOpen}>
      <button className="sidebar-section-toggle" type="button" aria-expanded={open} aria-controls={'sidebar-section-' + section}
        onClick={() => setSections(previous => ({ ...previous, [section]: !previous[section] }))}>
        {title}<ChevronRight aria-hidden="true" />
      </button>
      {children && <div className="heading-actions">{children}</div>}
    </div>
  }

  function settingsButton(section: 'projects' | 'recent') {
    const open = menu?.kind === 'settings' && menu.section === section
    return <TooltipButton className="icon" label={section === 'projects' ? '项目显示设置' : '整理侧边栏'}
      aria-haspopup="menu" aria-expanded={open} disabled={!projects || !ready || busy}
      onClick={event => toggleMenu({ anchor: event.currentTarget, kind: 'settings', section })}><SlidersHorizontal /></TooltipButton>
  }

  function conversationRows(items: Conversation[], section: RowSection) {
    return items.map(item => {
      const open = menu?.kind === 'conversation' && menu.item === item.id && sameSection(menu.section, section)
      const selected = item.id === active && sameSection(section, selectedSection)
      const status = activity.get(item.id)
      const rowDrop = section.kind + ':' + (section.kind === 'project' ? section.id + ':' : '') + item.id
      return <div key={item.id} className={'recent-row ' + (selected ? 'selected' : '')}
        data-open={open} data-drop={drop === rowDrop} draggable={!busy}
        onDragStart={event => startDrag(event, { kind: 'conversation', id: item.id, section })}
        onDragEnd={endDrag} onDragOver={event => allowDrop(event, rowDrop)}
        onDragLeave={leaveDrop}
        onDrop={event => void dropOn(event, section, item.id)}>
        <TooltipButton className="conversation-link" label={item.title} aria-current={selected ? 'page' : undefined}
          onClick={() => choose(item.id)}>
          <span className="sidebar-conversation-title" data-title-pending={titlePending(item.id) || undefined}>{item.title}</span>
        </TooltipButton>
        <div className="sidebar-row-trailing">
          {status && <span className="sidebar-row-status" data-status={status} aria-label={conversationStatusLabels[status]}
            role="img">{status === 'running' && <LoaderCircle aria-hidden="true" />}{status === 'waiting_for_input' && <HelpCircle aria-hidden="true" />}</span>}
          {!status && item.locked && <Lock className="sidebar-row-status" role="img" aria-label="聊天已锁定" />}
          <TooltipButton className="icon sidebar-pin-button" label={(item.pinned ? '取消置顶 ' : '置顶 ') + item.title}
            tooltip={item.pinned ? '取消置顶' : '置顶'} aria-pressed={item.pinned} disabled={busy}
            onClick={() => run(() => togglePin(item))}><Pin /></TooltipButton>
          <TooltipButton className="icon" label={'会话选项 ' + item.title} tooltip="会话选项"
            aria-haspopup="menu" aria-expanded={open} disabled={busy}
            onClick={event => toggleMenu({ anchor: event.currentTarget, kind: 'conversation', item: item.id, section })}>
            <MoreHorizontal />
          </TooltipButton>
        </div>
      </div>
    })
  }

  function projectRow(project: SidebarGroup) {
    const selected = project.id === activeProject && !active
    const open = menu?.kind === 'project' && menu.item === project.id
    const section: RowSection = { kind: 'project', id: project.id }
    const items = rowsFor(section)
    const key = 'project:' + project.id
    return <section className="sidebar-project" key={project.id} aria-label={'项目 ' + project.title} data-drop={drop === key}
      onDragOver={event => allowDrop(event, key)}
      onDragLeave={leaveDrop}
      onDrop={event => void dropOn(event, section)}>
      <div className={'recent-row sidebar-project-row ' + (selected ? 'selected' : '')} data-open={open}
        draggable={!busy} onDragStart={event => startDrag(event, { kind: 'project', id: project.id })} onDragEnd={endDrag}>
        <TooltipButton className="sidebar-project-toggle" aria-expanded={!project.collapsed}
          aria-controls={'sidebar-project-' + project.id} label={project.title} disabled={busy}
          onClick={() => run(() => putProject({ ...project, collapsed: !project.collapsed }))}>
          <span className="sidebar-project-symbol"><ProjectIcon project={project} /><ChevronRight aria-hidden="true" /></span>
          <span>{project.title}</span>
        </TooltipButton>
        <div className="sidebar-row-trailing">
          <TooltipButton className="icon" label={'项目选项 ' + project.title} tooltip="项目选项"
            aria-haspopup="menu" aria-expanded={open} disabled={busy}
            onClick={event => toggleMenu({ anchor: event.currentTarget, kind: 'project', item: project.id })}><MoreHorizontal /></TooltipButton>
          <TooltipButton className="icon" label={'在项目中开始聊天 ' + project.title} tooltip="在项目中开始聊天"
            disabled={busy} onClick={() => run(() => beginProjectChat(project))}><SquarePen /></TooltipButton>
        </div>
      </div>
      <div id={'sidebar-project-' + project.id} className="sidebar-project-chats" hidden={project.collapsed}>
        {items.length ? conversationRows(items, section) : <p className="sidebar-empty">暂无聊天</p>}
      </div>
    </section>
  }

  const item = menu?.kind === 'conversation' ? ordinary.find(chat => chat.id === menu.item) : undefined
  const project = menu?.kind === 'project' ? groups.find(group => group.id === menu.item) : undefined
  const menuItems = menu?.kind === 'settings' ? settingsMenu(menu.section)
    : menu?.kind === 'project' && project ? projectMenu(project)
    : menu?.kind === 'conversation' && item ? conversationMenu(item, menu.section) : undefined
  const menuKey = menu?.kind === 'conversation' ? [menu.kind, menu.item, menu.section.kind].join(':')
    : menu?.kind === 'settings' ? menu.kind + ':' + menu.section : menu?.item

  return <SidebarScroll busy={busy}>
    {(pinnedItems.length > 0 || pinnedProjects.length > 0) && <section aria-label="置顶会话" className="sidebar-section">
      {heading('pinned', '置顶')}
      <div id="sidebar-section-pinned" hidden={!sections.pinned}>
        {pinnedProjects.map(projectRow)}
        {conversationRows(pinnedItems, { kind: 'pinned' })}
      </div>
    </section>}
    {settings.showGroups && <section aria-label="项目" className="sidebar-section">
      {heading('projects', '项目', <>
        {settingsButton('projects')}
        <TooltipButton className="icon" label="创建项目" disabled={!projects || busy}
          onClick={() => { closeMenu(); setEditing({}) }}><Plus /></TooltipButton>
      </>)}
      <div id="sidebar-section-projects" hidden={!sections.projects}>
        {shownProjects.map(projectRow)}
        {!!projects && !shownProjects.length && !pinnedProjects.length && <p className="sidebar-empty">没有项目</p>}
      </div>
    </section>}
    <section aria-label="最近会话" className="sidebar-section ungrouped-conversations"
      data-drop={drop === 'recent'} onDragOver={event => allowDrop(event, 'recent')}
      onDragLeave={leaveDrop}
      onDrop={event => void dropOn(event, { kind: 'recent' })}>
      {heading('recent', '最近', <>
        {settingsButton('recent')}
        <TooltipButton className="icon new-conversation" label="新聊天" onClick={newChat}><SquarePen /></TooltipButton>
      </>)}
      <div id="sidebar-section-recent" hidden={!sections.recent}>
        {conversationRows(recent, { kind: 'recent' })}
        {!recent.length && <p className="sidebar-empty">{ordinary.length ? '没有符合条件的聊天' : '还没有聊天'}</p>}
      </div>
    </section>
    {visible && menu && menuItems && <SidebarMenu key={menuKey}
      anchor={menu.anchor} close={closeMenu} label={menu.kind === 'settings' ? '侧栏选项' : menu.kind === 'project' ? '项目选项' : '会话选项'}
      items={menuItems} compact={menu.kind !== 'settings'} />}
    {visible && editing && <ProjectSettingsDialog project={editing.project} close={() => setEditing(undefined)} save={saveProject}
      report={report} busy={busy} remove={() => { if (editing.project) confirmProjectDeletion(editing.project) }} />}
    {visible && confirmation && <ConfirmAction action={confirmation} close={() => setConfirmation(undefined)} />}
  </SidebarScroll>
}
