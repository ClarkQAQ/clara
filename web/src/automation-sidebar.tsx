import { useEffect, useRef, useState } from 'react'
import { formatAccountTime } from './account-time'
import { AutomationMenu, triggerLabels, type AutomationStore } from './automations'
import { ChevronRightIcon, ClockIcon, PlusIcon, SearchIcon, SettingsSliderIcon } from './openai-icons'
import { usePreferences } from './preferences'
import type { Automation } from './rpc/cloud/v1/integrations_pb'
import { SidebarMenu } from './sidebar-menu'
import { TooltipButton } from './tooltip'

const groups = [
  { key: 'enabled', label: '已启用', enabled: true },
  { key: 'paused', label: '已暂停', enabled: false },
] as const

export const agentTickSelection = 'agent-tick'
export const agentTickLabel = '心跳'

export function useAutomationSidebar() {
  const [searchOpen, setSearchOpen] = useState(false)
  const [term, setTerm] = useState('')
  const [filter, setFilter] = useState({ enabled: true, paused: true })
  const searchInput = useRef<HTMLInputElement>(null)

  useEffect(() => {
    if (searchOpen) searchInput.current?.focus({ preventScroll: true })
  }, [searchOpen])

  function toggleSearch() {
    if (searchOpen) setTerm('')
    setSearchOpen(!searchOpen)
  }

  return { searchOpen, term, setTerm, filter, setFilter, searchInput, toggleSearch }
}

type SidebarState = ReturnType<typeof useAutomationSidebar>

export function AutomationSidebarTools({ sidebar }: { sidebar: SidebarState }) {
  const [anchor, setAnchor] = useState<HTMLButtonElement>()
  return <>
    <TooltipButton className="icon" label="筛选任务" aria-haspopup="menu" aria-expanded={!!anchor}
      onClick={event => setAnchor(anchor ? undefined : event.currentTarget)}><SettingsSliderIcon aria-hidden="true" /></TooltipButton>
    <TooltipButton className="icon" label="搜索任务" aria-controls={sidebar.searchOpen ? 'automation-task-search' : undefined}
      aria-pressed={sidebar.searchOpen} onClick={sidebar.toggleSearch}><SearchIcon aria-hidden="true" /></TooltipButton>
    {anchor && <SidebarMenu anchor={anchor} close={() => setAnchor(undefined)} label="筛选任务" items={groups.map(({ key, label }) => ({
      id: key, label, checked: sidebar.filter[key], checkbox: true,
      action: () => sidebar.setFilter(previous => ({ ...previous, [key]: !previous[key] })),
    }))} />}
  </>
}

export function AutomationSidebar({ sidebar, store, selected, create, open, edit }: {
  sidebar: SidebarState; store: AutomationStore; selected: string; create: () => void;
  open: (id: string) => void; edit: (item: Automation) => void;
}) {
  const {timezone} = usePreferences()
  const [expanded, setExpanded] = useState({ enabled: true, paused: true })
  const term = sidebar.term.trim().toLocaleLowerCase()
  const categories = groups.filter(({ key }) => sidebar.filter[key]).map(group => ({
    ...group, rules: store.items.filter(item => item.enabled === group.enabled && item.title.toLocaleLowerCase().includes(term)),
  })).filter(group => group.rules.length > 0)

  return <nav className="nav-content automation-sidebar" aria-label="自动化任务">
    {sidebar.searchOpen && <label className="sidebar-search" id="automation-task-search">
      <SearchIcon aria-hidden="true" />
      <input aria-label="搜索任务" placeholder="搜索任务" ref={sidebar.searchInput}
        value={sidebar.term} onChange={event => sidebar.setTerm(event.target.value)} />
    </label>}
    <button className="nav-row" type="button" onClick={create}><PlusIcon aria-hidden="true" />新建任务</button>
    <button className={'nav-row' + (selected === agentTickSelection ? ' selected' : '')} type="button"
      aria-current={selected === agentTickSelection ? 'page' : undefined} onClick={() => open(agentTickSelection)}>
      <ClockIcon aria-hidden="true" />{agentTickLabel}
    </button>
    {categories.map(({ key, label, rules }) => <section key={key} aria-label={label} className="automation-sidebar-group">
      <div className="nav-caption recent-heading sidebar-section-heading">
        <button className="sidebar-section-toggle" type="button" aria-expanded={expanded[key]} aria-controls={'automation-sidebar-' + key}
          onClick={() => setExpanded(previous => ({ ...previous, [key]: !previous[key] }))}>
          {label}<ChevronRightIcon aria-hidden="true" />
        </button>
      </div>
      <div id={'automation-sidebar-' + key} hidden={!expanded[key]}>
        {rules.map(item => {
          const kind = item.trigger.case ?? 'cron'
          const summary = item.enabled && kind === 'cron' && item.nextAt
            ? formatAccountTime(item.nextAt, timezone) + ' · ' + triggerLabels[kind]
            : triggerLabels[kind]
          const summaryId = 'automation-task-summary-' + item.id
          return <div key={item.id} className={'recent-row automation-sidebar-row ' + (selected === item.id ? 'selected' : '')}>
            <button className="conversation-link" type="button" aria-label={item.title}
              aria-current={selected === item.id ? 'page' : undefined} aria-describedby={summaryId} onClick={() => open(item.id)}>
              <span>{item.title}</span><small id={summaryId}>{summary}</small>
            </button>
            <AutomationMenu item={item} label={'任务选项 ' + item.title} store={store} open={() => open(item.id)} edit={() => edit(item)} />
          </div>
        })}
      </div>
    </section>)}
    {!categories.length && <p className="nav-caption">{store.items.length ? '没有匹配的任务' : '暂无自动化任务'}</p>}
  </nav>
}
