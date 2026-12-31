import { t } from '../../../../web/src/shared/i18n'
import { useEffect, useState, type ReactNode } from 'react'
import {
  Archive, ArrowDown, ArrowUp, HelpCircle,
  LoaderCircle, Lock, PinOff, Settings, Trash2, Unlock,
} from 'lucide-react'
import { api } from '../../../../web/src/shared/api/api'
import type { ConversationIndicator } from '../timeline/conversation-activity'
import { useDeleteConversationConfirmation } from '../conversation-delete'
import { ConfirmAction, type ConfirmActionOptions } from '../../../../web/src/shared/ui/dialog'
import {
  ChevronRightIcon, ComposeIcon, DotsIcon, FolderIcon, PinFilledIcon, PinIcon, PlusIcon,
  SettingsSliderIcon,
} from '../../../../web/src/shared/ui/openai-icons'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import { ProjectIcon, ProjectSettingsDialog, type ProjectSettings } from './project-settings'
import { SidebarMenu, type SidebarMenuItem } from '../../../../web/src/shared/ui/sidebar-menu'
import { SidebarScroll } from '../../../../web/src/app/shell/sidebar-scroll'
import { TooltipButton } from '../../../../web/src/shared/ui/tooltip'
import type { Conversation } from '../../../../web/src/rpc/cloud/v1/conversations_pb'
import type { SidebarGroup, SidebarState } from '../../../../web/src/rpc/cloud/v1/preferences_pb'
import { conversationSections, sameSection, type Section, type RowSection } from './conversation-sections'
import { useSidebarOrder, shift } from './use-sidebar-order'
import { sidebarSettingsMenu } from './sidebar-settings-menu'
import './sidebar-conversations.css'

const conversationStatusLabels = {unread: 'chat.sidebar.unread', queued: 'common.state.queued', running: 'chat.html.generating', waiting_for_device: 'chat.pending.offline', waiting_for_input: 'chat.sidebar.waiting'} as const
type Menu = { anchor: HTMLButtonElement } & (
  { kind: 'settings'; section: 'projects' | 'recent' } |
  { kind: 'conversation'; item: string; section: RowSection } |
  { kind: 'project'; item: string }
)

export function SidebarConversations({
  conversations, active, choose, newChat, rename, report, projects,
  activeProject, newProjectChat, activity, titlePending, visible, children,
}: {
  children?: ReactNode
  conversations: Conversation[]
  active: string
  choose: (id: string) => void
  newChat: () => void
  rename: (item: Conversation) => void
  report: (error: unknown) => void
  projects?: SidebarState
  activeProject: string
  newProjectChat: (project: SidebarGroup) => void
  activity: ReadonlyMap<string, ConversationIndicator>
  titlePending: (id: string) => boolean
  visible: boolean
}) {
  const { sidebar: settings, setSidebar, ready } = usePreferences()
  const deleteConversation = useDeleteConversationConfirmation()
  const [menu, setMenu] = useState<Menu>()
  const [editing, setEditing] = useState<{ project?: SidebarGroup }>()
  const [confirmation, setConfirmation] = useState<ConfirmActionOptions>()
  useEffect(() => {
    if (visible) return
    setMenu(undefined)
    setEditing(undefined)
    setConfirmation(undefined)
  }, [visible])
  const [sections, setSections] = useState<Record<Section, boolean>>({ pinned: true, projects: true, recent: true })
  const rows = conversationSections(conversations, projects, settings, sections, active, activeProject)
  const {groups, ordinary, ordered, assigned, pinnedProjects, shownProjects, pinnedItems, recent, selectedSection, rowsFor} = rows
  const {busy, mutate, move, changeSort, drop, startDrag, endDrag, allowDrop, leaveDrop, dropOn} =
    useSidebarOrder(projects, rows, report)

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
      title: t('chat.project.delete'),
      description: t('chat.sidebar.deleteWarning', { title: project.title }),
      label: t('chat.project.delete'),
      danger: true,
      run: async () => {
        await mutate(version => api.deleteSidebarGroup({ id: project.id, version }))
        setEditing(undefined)
      },
    })
  }

  async function saveProject(value: ProjectSettings) {
    const previous = editing?.project
    await mutate(version => api.putSidebarGroup({
      version, group: {id:previous?.id ?? '',collapsed:previous?.collapsed ?? false,pinned:previous?.pinned ?? false,...value},
    }))
    setEditing(undefined)
    setSections(previous => ({ ...previous, projects: true }))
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
      { id: 'pin-project', label: project.pinned ? t('chat.sidebar.unpinProject') : t('chat.sidebar.pinProject'), icon: project.pinned ? <PinOff /> : <PinIcon />,
        action: () => run(async () => {
          await putProject({ ...project, pinned: !project.pinned })
          if (!project.pinned) setSections(previous => ({ ...previous, pinned: true }))
        }) },
      { id: 'project-settings', label: t('chat.project.settings'), icon: <Settings />, action: () => { closeMenu(true); setEditing({ project }) } },
      ...(settings.sort === 'manual' ? [
        { id: 'project-up', label: t('chat.sidebar.projectUp'), icon: <ArrowUp />, disabled: index === 0, action: () => moveProject(-1) },
        { id: 'project-down', label: t('chat.sidebar.projectDown'), icon: <ArrowDown />, disabled: index === peers.length - 1, action: () => moveProject(1) },
      ] : []),
      { id: 'delete-project', label: t('chat.project.delete'), icon: <Trash2 />, danger: true, separated: true,
        action: () => {
          closeMenu(true)
          confirmProjectDeletion(project)
        } },
    ]
  }

  async function togglePin(item: Conversation) {
    await api.setConversationPresentation({ id: item.id, pinned: !item.pinned })
    if (!item.pinned) setSections(previous => ({ ...previous, pinned: true }))
  }

  function conversationMenu(item: Conversation, section: RowSection): SidebarMenuItem[] {
    const peers = rowsFor(section)
    const index = peers.findIndex(peer => peer.id === item.id)
    const moveInList = (direction: number) => {
      const target = peers[index + direction]
      if (!target) return
      const conversationIds = shift(ordered.map(chat => chat.id), item.id, target.id)
      run(() => mutate(version => api.reorderSidebar({ version, conversationIds })))
    }
    const root: SidebarMenuItem[] = [
      { id: 'rename', label: t('chat.menu.rename'), icon: <ComposeIcon />, disabled: item.locked, action: () => { closeMenu(true); rename(item) } },
      { id: 'pin', label: item.pinned ? t('chat.sidebar.unpin') : t('chat.sidebar.pin'), icon: item.pinned ? <PinOff /> : <PinIcon />,
        action: () => run(() => togglePin(item)) },
      { id: 'lock', label: item.locked ? t('chat.menu.unlock') : t('chat.menu.lock'), icon: item.locked ? <Unlock /> : <Lock />,
        action: () => run(() => api.setConversationLocked({ id: item.id, locked: !item.locked })) },
    ]
    if (settings.sort === 'manual') root.push(
      { id: 'up', label: t('chat.sidebar.chatUp'), icon: <ArrowUp />, disabled: index <= 0, action: () => moveInList(-1) },
      { id: 'down', label: t('chat.sidebar.chatDown'), icon: <ArrowDown />, disabled: index < 0 || index === peers.length - 1, action: () => moveInList(1) },
    )
    root.push(
      { id: 'archive', label: t('chat.menu.archive'), icon: <Archive />, separated: true, disabled: item.locked, action: () => run(async () => {
        await api.updateConversation({ id: item.id, archived: true })
        if (item.id === active) newChat()
      }) },
      { id: 'delete', label: t('common.delete'), icon: <Trash2 />, danger: true, disabled: item.locked, action: () => {
        closeMenu(true)
        setConfirmation(deleteConversation(item, () => { if (item.id === active) newChat() }))
      } },
    )
    if (groups.length) root.push({
      id: 'move', label: t('chat.sidebar.move'), icon: <FolderIcon />, separated: true, disabled: item.locked, items: [
        { id: 'unassigned', label: t('chat.sidebar.noProject'), checked: !assigned(item), action: () => run(() => move(item.id, '')) },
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
        {title}<ChevronRightIcon />
      </button>
      {children && <div className="heading-actions">{children}</div>}
    </div>
  }

  function settingsButton(section: 'projects' | 'recent') {
    const open = menu?.kind === 'settings' && menu.section === section
    return <TooltipButton className="icon" label={section === 'projects' ? t('chat.sidebar.display') : t('chat.sidebar.organize')}
      aria-haspopup="menu" aria-expanded={open} disabled={!projects || !ready || busy}
      onClick={event => toggleMenu({ anchor: event.currentTarget, kind: 'settings', section })}><SettingsSliderIcon /></TooltipButton>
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
          {status && <span className="sidebar-row-status" data-status={status} aria-label={t(conversationStatusLabels[status])}
            role="img">{status === 'running' && <LoaderCircle aria-hidden="true" />}{(status === 'waiting_for_input' || status === 'waiting_for_device') && <HelpCircle aria-hidden="true" />}</span>}
          {!status && item.locked && <Lock className="sidebar-row-status" role="img" aria-label={t('chat.locked')} />}
          <TooltipButton className="icon sidebar-pin-button" label={t(item.pinned ? 'chat.sidebar.unpinLabel' : 'chat.sidebar.pinLabel', { title: item.title })}
            tooltip={item.pinned ? t('chat.sidebar.unpin') : t('chat.sidebar.pin')} aria-pressed={item.pinned} disabled={busy}
            onClick={() => run(() => togglePin(item))}>{item.pinned ? <PinFilledIcon /> : <PinIcon />}</TooltipButton>
          <TooltipButton className="icon" label={t('chat.sidebar.chatOptionsFor', { title: item.title })} tooltip={t('chat.sidebar.chatOptions')}
            aria-haspopup="menu" aria-expanded={open} disabled={busy}
            onClick={event => toggleMenu({ anchor: event.currentTarget, kind: 'conversation', item: item.id, section })}>
            <DotsIcon />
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
    return <section className="sidebar-project" key={project.id} aria-label={t('chat.sidebar.project', { title: project.title })} data-drop={drop === key}
      onDragOver={event => allowDrop(event, key)}
      onDragLeave={leaveDrop}
      onDrop={event => void dropOn(event, section)}>
      <div className={'recent-row sidebar-project-row ' + (selected ? 'selected' : '')} data-open={open}
        draggable={!busy} onDragStart={event => startDrag(event, { kind: 'project', id: project.id })} onDragEnd={endDrag}>
        <TooltipButton className="sidebar-project-toggle" aria-expanded={!project.collapsed}
          aria-controls={'sidebar-project-' + project.id} label={project.title} disabled={busy}
          onClick={() => run(() => putProject({ ...project, collapsed: !project.collapsed }))}>
          <span className="sidebar-project-symbol"><ProjectIcon project={project} expanded={!project.collapsed} /><ChevronRightIcon /></span>
          <span>{project.title}</span>
        </TooltipButton>
        <div className="sidebar-row-trailing">
          <TooltipButton className="icon" label={t('chat.sidebar.projectOptionsFor', { title: project.title })} tooltip={t('chat.sidebar.projectOptions')}
            aria-haspopup="menu" aria-expanded={open} disabled={busy}
            onClick={event => toggleMenu({ anchor: event.currentTarget, kind: 'project', item: project.id })}><DotsIcon /></TooltipButton>
          <TooltipButton className="icon" label={t('chat.sidebar.startIn', { title: project.title })} tooltip={t('chat.sidebar.start')}
            disabled={busy} onClick={() => run(() => beginProjectChat(project))}><ComposeIcon /></TooltipButton>
        </div>
      </div>
      <div id={'sidebar-project-' + project.id} className="sidebar-project-chats" hidden={project.collapsed}>
        {items.length ? conversationRows(items, section) : <p className="sidebar-empty">{t('chat.sidebar.empty')}</p>}
      </div>
    </section>
  }

  const item = menu?.kind === 'conversation' ? ordinary.find(chat => chat.id === menu.item) : undefined
  const project = menu?.kind === 'project' ? groups.find(group => group.id === menu.item) : undefined
  const menuItems = menu?.kind === 'settings' ? sidebarSettingsMenu(menu.section, settings, setSidebar, changeSort, run)
    : menu?.kind === 'project' && project ? projectMenu(project)
    : menu?.kind === 'conversation' && item ? conversationMenu(item, menu.section) : undefined
  const menuKey = menu?.kind === 'conversation' ? [menu.kind, menu.item, menu.section.kind].join(':')
    : menu?.kind === 'settings' ? menu.kind + ':' + menu.section : menu?.item

  return <SidebarScroll busy={busy}>
    {children}
    {(pinnedItems.length > 0 || pinnedProjects.length > 0) && <section aria-label={t('chat.sidebar.pinned')} className="sidebar-section">
      {heading('pinned', t('chat.sidebar.pin'))}
      <div id="sidebar-section-pinned" hidden={!sections.pinned}>
        {pinnedProjects.map(projectRow)}
        {conversationRows(pinnedItems, { kind: 'pinned' })}
      </div>
    </section>}
    {settings.showGroups && <section aria-label={t('chat.search.projects')} className="sidebar-section">
      {heading('projects', t('chat.search.projects'), <>
        {settingsButton('projects')}
        <TooltipButton className="icon" label={t('chat.project.create')} disabled={!projects || busy}
          onClick={() => { closeMenu(); setEditing({}) }}><PlusIcon /></TooltipButton>
      </>)}
      <div id="sidebar-section-projects" hidden={!sections.projects}>
        {shownProjects.map(projectRow)}
        {!!projects && !shownProjects.length && !pinnedProjects.length && <p className="sidebar-empty">{t('chat.sidebar.noProjects')}</p>}
      </div>
    </section>}
    <section aria-label={t('chat.sidebar.recentChats')} className="sidebar-section ungrouped-conversations"
      data-drop={drop === 'recent'} onDragOver={event => allowDrop(event, 'recent')}
      onDragLeave={leaveDrop}
      onDrop={event => void dropOn(event, { kind: 'recent' })}>
      {heading('recent', t('chat.sidebar.recent'), <>
        {settingsButton('recent')}
        <TooltipButton className="icon new-conversation" label={t('chat.sidebar.new')} onClick={newChat}><ComposeIcon /></TooltipButton>
      </>)}
      <div id="sidebar-section-recent" hidden={!sections.recent}>
        {conversationRows(recent, { kind: 'recent' })}
        {!recent.length && <p className="sidebar-empty">{ordinary.length ? t('chat.sidebar.noMatches') : t('chat.search.empty')}</p>}
      </div>
    </section>
    {visible && menu && menuItems && <SidebarMenu key={menuKey}
      anchor={menu.anchor} close={closeMenu} label={menu.kind === 'settings' ? t('chat.sidebar.options') : menu.kind === 'project' ? t('chat.sidebar.projectOptions') : t('chat.sidebar.chatOptions')}
      items={menuItems} compact={menu.kind !== 'settings'} />}
    {visible && editing && <ProjectSettingsDialog project={editing.project} close={() => setEditing(undefined)} save={saveProject}
      report={report} busy={busy} remove={() => { if (editing.project) confirmProjectDeletion(editing.project) }} />}
    {visible && confirmation && <ConfirmAction action={confirmation} close={() => setConfirmation(undefined)} />}
  </SidebarScroll>
}
