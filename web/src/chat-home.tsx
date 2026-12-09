import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Cloud } from 'lucide-react'
import { HomeGreeting } from './clara-avatar'
import { ChevronDownIcon, CloseIcon, DesktopIcon, FolderIcon } from './openai-icons'
import { SidebarMenu, type SidebarMenuItem } from './sidebar-menu'
import { TooltipButton } from './tooltip'

export type ChatHomeProps = {
  avatar?: string
  color?: string
  name: string
  inputActive?: boolean
  visible?: boolean
  greetingVisit?: number
  children: ReactNode
}

export function ChatHome({children, greetingVisit, ...greeting}: ChatHomeProps) {
  return <section className="home">
    {greetingVisit !== undefined && <HomeGreeting key={greetingVisit} {...greeting} />}
    <div className="home-compose">{children}</div>
  </section>
}

export type ComposerWorkspaceProps = {
  location: {label: string; cloud?: boolean; items?: readonly SidebarMenuItem[]}
  projects: readonly SidebarMenuItem[]
  selectedProject?: {label: string; icon?: ReactNode}
  clearProject: () => void
  projectAction?: SidebarMenuItem
  projectLoading?: boolean
  busy?: boolean
  onOpen: () => void
}

type WorkspaceMenu = 'location' | 'project'

function closeOnSelect(items: readonly SidebarMenuItem[], close: () => void): SidebarMenuItem[] {
  return items.map(item => item.items ? {...item, items: closeOnSelect(item.items, close)} : {...item, action: () => {
    close()
    item.action()
  }})
}

export function ComposerWorkspace({location, projects, selectedProject, clearProject, projectAction, projectLoading,
  busy, onOpen}: ComposerWorkspaceProps) {
  const [menu, setMenu] = useState<WorkspaceMenu>()
  const locationButton = useRef<HTMLButtonElement>(null)
  const projectButton = useRef<HTMLButtonElement>(null)
  const activeMenu = busy ? undefined : menu
  const locationLabel = `工作位置 · ${location.label}`
  const projectLabel = selectedProject ? `选择项目 · ${selectedProject.label}` : '选择项目'
  const LocationIcon = location.cloud ? Cloud : DesktopIcon
  const anchor = activeMenu === 'location' ? locationButton.current : projectButton.current
  const projectItems = projectAction ? [...projects, projectAction] : projects
  const projectStatus = projectLoading ? '正在读取项目…' : '暂无项目'
  const items = activeMenu === 'location' ? location.items ?? []
    : projectItems.length ? projectItems
    : [{id: 'status', label: projectStatus, disabled: true, action: () => {}}]

  useEffect(() => {
    if (busy) setMenu(undefined)
  }, [busy])

  function toggle(next: WorkspaceMenu) {
    if (activeMenu === next) {
      setMenu(undefined)
    } else {
      onOpen()
      setMenu(next)
    }
  }

  function closeAndFocus() {
    setMenu(undefined)
    anchor?.focus({preventScroll: true})
  }

  return <div className="composer-workspace" role="group" aria-label="工作环境">
    {location.items?.length ? <TooltipButton ref={locationButton} className="composer-workspace-trigger composer-workspace-location"
      label={locationLabel} side="above" disabled={busy} aria-haspopup="menu" aria-expanded={activeMenu === 'location'} onClick={() => toggle('location')}>
      <LocationIcon aria-hidden="true" /><span>{location.label}</span><ChevronDownIcon className="composer-workspace-chevron" />
    </TooltipButton> : <span className="composer-workspace-trigger composer-workspace-location">
      <LocationIcon aria-hidden="true" /><span>{location.label}</span>
    </span>}
    <div className="composer-workspace-project">
      <TooltipButton ref={projectButton} className="composer-workspace-trigger"
        label={projectLabel} side="above" disabled={busy} data-selected={!!selectedProject} aria-haspopup="menu" aria-expanded={activeMenu === 'project'} onClick={() => toggle('project')}
        onKeyDown={event => {
          if (activeMenu !== 'project') return
          if (event.key === 'Tab') setMenu(undefined)
          if (event.key !== 'Escape') return
          event.preventDefault()
          event.stopPropagation()
          closeAndFocus()
        }}>
        {selectedProject?.icon ?? <FolderIcon />}<span>{selectedProject?.label ?? '选择项目'}</span><ChevronDownIcon className="composer-workspace-chevron" />
      </TooltipButton>
      {selectedProject && <TooltipButton className="composer-workspace-clear" label="不在项目中工作" side="above" disabled={busy} onClick={() => {
        setMenu(undefined)
        clearProject()
        projectButton.current?.focus({preventScroll: true})
      }}><CloseIcon /></TooltipButton>}
    </div>
    {activeMenu && anchor && <SidebarMenu key={activeMenu === 'project' && !projectItems.length ? projectStatus : activeMenu}
      anchor={anchor} label={activeMenu === 'location' ? '工作位置' : '选择项目'}
      items={closeOnSelect(items, closeAndFocus)} preferAbove close={() => setMenu(undefined)} />}
  </div>
}
