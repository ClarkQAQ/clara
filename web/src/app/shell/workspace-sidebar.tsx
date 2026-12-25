import { t } from '../../shared/i18n'
import { useMemo } from 'react'
import { Lock } from 'lucide-react'
import { useErrorReporter } from '../../shared/errors/error-provider'
import type { Conversation } from '../../rpc/cloud/v1/conversations_pb'
import type { SidebarGroup } from '../../rpc/cloud/v1/preferences_pb'
import type { useSidebarBilling } from '../../features/settings/account/account-usage'
import { ManagementNavigation, settingsNavGroups } from '../../features/settings/settings-navigation'
import { isSecuritySubpage, settingsPageSection } from '../../features/settings/settings-route'
import { adminNavGroups } from '../../features/admin/admin-route'
import { SidebarResize } from './sidebar-resize'
import { WorkspaceDestinations } from './workspace-destinations'
import { claraBrandName } from '../../features/personal-agent/personal-agent-name'
import { PendingConversations } from '../../features/chat/sidebar/pending-conversations'
import { SidebarConversations } from '../../features/chat/sidebar/sidebar-conversations'
import { conversationIndicator, type useConversationWorkspace, type ConversationIndicator } from '../../features/chat/timeline/conversation-activity'
import { ClaraAvatar, defaultPersonalAgentAvatarPath } from '../../features/personal-agent/clara-avatar'
import { ComposeIcon, SearchIcon, SidebarIcon } from '../../shared/ui/openai-icons'
import { IconButton } from '../../shared/ui/icon-button'
import type { useNavigationDrawer } from './use-navigation-drawer'
import { AccountMenu } from './account-menu'
import type { ShellProps, Page, useWorkspaceNavigation } from './use-workspace-navigation'

const searchShortcut = /Mac|iPhone|iPad/.test(navigator.platform) ? '⌘K' : 'Ctrl+K'

export function WorkspaceSidebar({shell, navigation, routes, workspace, billing, page, active,
  current, clara, viewPlans, personalAgentName, sidebarFaceVisible, workspaceChatSelected,
  activeProject, newProjectChat, openClara, titlePending, setRenameItem, logout}: {
  shell: ShellProps
  navigation: ReturnType<typeof useNavigationDrawer>
  routes: ReturnType<typeof useWorkspaceNavigation>
  workspace: ReturnType<typeof useConversationWorkspace>
  billing: ReturnType<typeof useSidebarBilling>
  page: Page
  active: string
  current?: Conversation
  clara?: Conversation
  viewPlans?: () => void
  personalAgentName: string
  sidebarFaceVisible: boolean
  workspaceChatSelected: boolean
  activeProject: string
  newProjectChat: (item: SidebarGroup) => void
  openClara: () => void
  titlePending: (id: string) => boolean
  setRenameItem: (item: Conversation) => void
  logout: () => Promise<void>
}) {
  const {admin, settings, account} = shell
  const {openSetting, openManagement, returnToApp, destination, choose} = routes
  const {drawer, sidebar, mobile, managementBackButton, openChatSearch, toggleSidebar, sidebarButton} = navigation
  const {conversations, activities, sidebar: projects} = workspace
  const report = useErrorReporter()
  const managementOpen = admin !== undefined || settings !== undefined
  const settingsSubpage = settings !== undefined && isSecuritySubpage(settings)
  const indicators = useMemo(() => {
    const result = new Map<string, ConversationIndicator>()
    for (const item of activities.values()) {
      const indicator = conversationIndicator(item)
      if (indicator) result.set(item.id, indicator)
    }
    return result
  }, [activities])
  const claraUnread = clara && indicators.get(clara.id) === 'unread'

  function newChat() {
    choose('chat')
  }

  return <div className="navigation">
    {managementOpen ? <aside id="workspace-sidebar" className="sidebar management-sidebar" inert={mobile && !drawer}
      aria-label={admin ? t('app.adminNavigation') : t('app.settingsNavigation')}>
      {admin ? <ManagementNavigation key="admin" label={t('app.admin')} searchLabel={t('app.searchAdmin')} groups={adminNavGroups()}
        selected={admin} choose={openManagement} leave={returnToApp} returnRef={managementBackButton} /> : settings &&
        <ManagementNavigation key="settings" label={t('app.settings')} searchLabel={t('app.searchSettings')} groups={settingsNavGroups()}
          selected={settingsSubpage ? 'security' : settingsPageSection(settings)} choose={openSetting} leave={returnToApp} returnRef={managementBackButton} />}
    </aside> : <><aside id="workspace-sidebar" className="sidebar" inert={mobile ? !drawer : !sidebar}
      aria-label={t('app.navigation')}>
      <div className="sidebar-heading"><strong>{claraBrandName}</strong>
        <IconButton label={t('app.searchChats')} shortcut={searchShortcut} onClick={openChatSearch}><SearchIcon/></IconButton>
        <IconButton ref={sidebarButton} label={t('app.collapse')} onClick={toggleSidebar}><SidebarIcon/></IconButton>
      </div><div className="sidebar-chat-content">
        <div className="nav-shortcuts">
          <button className="nav-row" onClick={newChat}><ComposeIcon />{t('app.newChat')}</button>
          <button className="nav-row" aria-current={workspaceChatSelected && current?.clara ? 'page' : undefined}
            aria-label={viewPlans ? personalAgentName + (clara ? t('app.readOnly') : t('app.viewPlans')) : personalAgentName} onClick={() => void openClara()}>
            <ClaraAvatar path={clara?.avatarPath ?? (current?.clara ? current.avatarPath : defaultPersonalAgentAvatarPath)}
              color={clara?.color} name={personalAgentName} shared="mirror" face={{visible: sidebarFaceVisible}} decorative />
            <span className="sidebar-clara-label">{personalAgentName}</span>
            {viewPlans && <Lock aria-hidden="true" />}
            {claraUnread && <span className="clara-shortcut-unread" aria-label={t('app.unread')} />}
          </button>
        </div>
        <SidebarConversations conversations={conversations} active={workspaceChatSelected ? active : ''} choose={id=>choose('chat',id)} newChat={newChat}
          rename={setRenameItem} report={report} projects={projects}
          activeProject={workspaceChatSelected ? activeProject : ''} newProjectChat={newProjectChat} activity={indicators} titlePending={titlePending}
          visible={sidebar || drawer}>
          <WorkspaceDestinations active={page === 'spaces' ? 'files' : page === 'calendar' ? 'reminders' : page}
            choose={destination} visible={mobile ? drawer : sidebar} />
          <PendingConversations conversations={viewPlans ? conversations.filter(chat => !chat.clara) : conversations} activities={activities} open={item => {
            workspace.dismiss(item.id)
            workspace.setTarget(item)
            choose('chat', item.id)
          }} />
        </SidebarConversations>
      </div>
      <AccountMenu account={account} billing={billing} navigation={navigation}
        openSetting={openSetting} openManagement={openManagement} logout={logout} />
    </aside>
    <SidebarResize /></>}
  </div>
}
