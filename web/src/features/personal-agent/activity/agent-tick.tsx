import { useRef, useState } from 'react'
import { ChevronDown, ListFilter } from 'lucide-react'
import { PlusIcon } from '../../../shared/ui/openai-icons'
import { SidebarMenu } from '../../../shared/ui/sidebar-menu'
import { TooltipButton } from '../../../shared/ui/tooltip'
import type { TickSubscription } from '../../../rpc/cloud/v1/integrations_pb'
import { ActivityRuns } from './activity-runs'
import { ActivityFollows } from './activity-follows'

const views = [['activity', '活动'], ['follows', '关注']] as const
export function AgentTickPage() {
  const [view, setView] = useState<typeof views[number][0]>('activity')
  const [filter, setFilter] = useState('')
  const [hideScheduled, setHideScheduled] = useState(false)
  const [menu, setMenu] = useState<{kind: 'view' | 'filter'; anchor: HTMLButtonElement}>()
  const [draft, setDraft] = useState<Partial<TickSubscription>>()
  const addFollow = useRef<HTMLButtonElement>(null)
  const activity = view === 'activity'

  function toggleMenu(kind: 'view' | 'filter', anchor: HTMLButtonElement) {
    setMenu(menu?.kind === kind ? undefined : {kind, anchor})
  }

  function select(action: () => void) {
    action()
    menu?.anchor.focus({preventScroll: true})
    setMenu(undefined)
  }

  return <section className="tick-activity-body">
    <header className="tick-activity-heading">
      <button className="tick-view-trigger" type="button" aria-haspopup="menu" aria-expanded={menu?.kind === 'view'}
        onClick={event => toggleMenu('view', event.currentTarget)} onKeyDown={event => {
          if (event.key !== 'ArrowDown' || menu?.kind === 'view') return
          event.preventDefault()
          toggleMenu('view', event.currentTarget)
        }}>{activity ? '活动' : '关注'}<ChevronDown aria-hidden="true" /></button>
      {activity ? <TooltipButton key="filter" className="icon" label="筛选活动" aria-haspopup="menu" aria-expanded={menu?.kind === 'filter'}
        onClick={event => toggleMenu('filter', event.currentTarget)}><ListFilter /></TooltipButton> :
        <TooltipButton key="add" ref={addFollow} className="icon" label="添加关注" aria-haspopup="dialog" onClick={() => setDraft({})}>
          <PlusIcon aria-hidden="true" />
        </TooltipButton>}
      {menu?.kind === 'view' && <SidebarMenu label="切换视图" anchor={menu.anchor} compact close={() => setMenu(undefined)} items={views.map(([id, label]) => ({
        id, label, checked: view === id, action: () => select(() => setView(id)),
      }))} />}
      {menu?.kind === 'filter' && <SidebarMenu label="筛选活动" anchor={menu.anchor} align="end" close={() => setMenu(undefined)} items={[
        ...[['', '全部'], ['running', '进行中'], ['needs_attention', '需要处理'], ['completed', '已完成']].map(([id, label]) => ({
          id: id || 'all', label, checked: filter === id, action: () => select(() => setFilter(id)),
        })),
        {id: 'scheduled', label: '隐藏定时活动', separated: true, checkbox: true, checked: hideScheduled, action: () => select(() => setHideScheduled(!hideScheduled))},
      ]} />}
    </header>
    <ActivityRuns key={`${filter}:${hideScheduled}`} active={activity} filter={filter} hideScheduled={hideScheduled} />
    {!activity && <ActivityFollows draft={draft} setDraft={setDraft} addFollow={addFollow} />}
  </section>
}
