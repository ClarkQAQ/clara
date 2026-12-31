import { t } from '../../../../web/src/shared/i18n'
import { ArrowDownUp, Eye, List, MessageCircle } from 'lucide-react'
import { FolderIcon, SidebarIcon } from '../../../../web/src/shared/ui/openai-icons'
import type { SidebarMenuItem } from '../../../../web/src/shared/ui/sidebar-menu'
import type { SidebarSettings } from '../../../../web/src/rpc/cloud/v1/preferences_pb'

export function sidebarSettingsMenu(section: 'projects' | 'recent', settings: SidebarSettings,
  setSidebar: (value: SidebarSettings) => Promise<void>, changeSort: (sort: string) => Promise<void>,
  run: (action: () => Promise<unknown>) => void): SidebarMenuItem[] {
  const root: SidebarMenuItem[] = [{
    id: 'arrange', label: t('chat.sidebar.organize'), icon: <SidebarIcon />, items: [
      { id: 'split', label: t('chat.sidebar.group'), icon: <FolderIcon />, checked: settings.showGroups,
        action: () => run(() => setSidebar({ ...settings, showGroups: true })) },
      { id: 'combined', label: t('chat.sidebar.merge'), icon: <List />, checked: !settings.showGroups,
        action: () => run(() => setSidebar({ ...settings, showGroups: false })) },
    ],
  }, {
    id: 'sort', label: section === 'projects' ? t('chat.sidebar.sortChats') : t('chat.sidebar.sort'), icon: <ArrowDownUp />, items: [
      { id: 'updated', label: t('chat.sidebar.updated'), checked: settings.sort !== 'manual', action: () => run(() => changeSort('updated')) },
      { id: 'manual', label: t('chat.sidebar.manual'), checked: settings.sort === 'manual', action: () => run(() => changeSort('manual')) },
    ],
  }]
  if (section === 'recent') {
    root.push({
      id: 'chat-type', label: t('chat.sidebar.type'), icon: <MessageCircle />,
      items: [['all', t('chat.sidebar.all')], ['ordinary', t('chat.sidebar.independent')], ['project', t('chat.sidebar.grouped')]].map(([type, label]) => ({
        id: type, label, checked: (settings.chatType || 'all') === type,
        action: () => run(() => setSidebar({ ...settings, chatType: type })),
      })),
    })
    const display: SidebarMenuItem[] = [
      { id: 'pinned', label: t('chat.sidebar.pinnedSection'), checked: settings.showPinned, checkbox: true,
        action: () => run(() => setSidebar({ ...settings, showPinned: !settings.showPinned })) },
    ]
    if (settings.showGroups) display.unshift(
      { id: 'project-chats', label: t('chat.sidebar.projectChats'), icon: <FolderIcon />, checked: !settings.hideProjectChats, checkbox: true,
        action: () => run(() => setSidebar({ ...settings, hideProjectChats: !settings.hideProjectChats })) },
      { id: 'empty-projects', label: t('chat.sidebar.emptyProjects'), checked: settings.showEmptyGroups, checkbox: true,
        action: () => run(() => setSidebar({ ...settings, showEmptyGroups: !settings.showEmptyGroups })) },
    )
    root.push({ id: 'display', label: t('chat.sidebar.show'), icon: <Eye />, items: display })
  }
  return root
}
