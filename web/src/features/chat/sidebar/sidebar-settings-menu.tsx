import { ArrowDownUp, Eye, List, MessageCircle } from 'lucide-react'
import { FolderIcon, SidebarIcon } from '../../../shared/ui/openai-icons'
import type { SidebarMenuItem } from '../../../shared/ui/sidebar-menu'
import type { SidebarSettings } from '../../../rpc/cloud/v1/preferences_pb'

export function sidebarSettingsMenu(section: 'projects' | 'recent', settings: SidebarSettings,
  setSidebar: (value: SidebarSettings) => Promise<void>, changeSort: (sort: string) => Promise<void>,
  run: (action: () => Promise<unknown>) => void): SidebarMenuItem[] {
  const root: SidebarMenuItem[] = [{
    id: 'arrange', label: '整理侧边栏', icon: <SidebarIcon />, items: [
      { id: 'split', label: '分项目显示', icon: <FolderIcon />, checked: settings.showGroups,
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
      { id: 'project-chats', label: '项目中的聊天', icon: <FolderIcon />, checked: !settings.hideProjectChats, checkbox: true,
        action: () => run(() => setSidebar({ ...settings, hideProjectChats: !settings.hideProjectChats })) },
      { id: 'empty-projects', label: '空项目', checked: settings.showEmptyGroups, checkbox: true,
        action: () => run(() => setSidebar({ ...settings, showEmptyGroups: !settings.showEmptyGroups })) },
    )
    root.push({ id: 'display', label: '显示', icon: <Eye />, items: display })
  }
  return root
}
