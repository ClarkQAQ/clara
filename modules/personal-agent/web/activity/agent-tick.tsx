import { t } from '../../../../web/src/shared/i18n'
import { useRef, useState } from 'react'
import { ChevronDown, ListFilter } from 'lucide-react'
import { PlusIcon } from '../../../../web/src/shared/ui/openai-icons'
import { SidebarMenu } from '../../../../web/src/shared/ui/sidebar-menu'
import { TooltipButton } from '../../../../web/src/shared/ui/tooltip'
import type { TickSubscription } from '../../../../web/src/rpc/cloud/v1/integrations_pb'
import { ActivityRuns } from './activity-runs'
import { ActivityFollows } from './activity-follows'

const views = [['activity', 'personal.activity.title'], ['follows', 'personal.activity.following']] as const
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
        }}>{activity ? t('personal.activity.title') : t('personal.activity.following')}<ChevronDown aria-hidden="true" /></button>
      {activity ? <TooltipButton key="filter" className="icon" label={t('personal.activity.filter')} aria-haspopup="menu" aria-expanded={menu?.kind === 'filter'}
        onClick={event => toggleMenu('filter', event.currentTarget)}><ListFilter /></TooltipButton> :
        <TooltipButton key="add" ref={addFollow} className="icon" label={t('personal.follows.add')} aria-haspopup="dialog" onClick={() => setDraft({})}>
          <PlusIcon aria-hidden="true" />
        </TooltipButton>}
      {menu?.kind === 'view' && <SidebarMenu label={t('personal.activity.switch')} anchor={menu.anchor} compact close={() => setMenu(undefined)} items={views.map(([id, label]) => ({
        id, label: t(label), checked: view === id, action: () => select(() => setView(id)),
      }))} />}
      {menu?.kind === 'filter' && <SidebarMenu label={t('personal.activity.filter')} anchor={menu.anchor} align="end" close={() => setMenu(undefined)} items={[
        ...[['', t('common.all')], ['running', t('chat.step.active')], ['needs_attention', t('personal.activity.attention')], ['completed', t('common.state.completed')]].map(([id, label]) => ({
          id: id || 'all', label, checked: filter === id, action: () => select(() => setFilter(id)),
        })),
        {id: 'scheduled', label: t('personal.activity.hide'), separated: true, checkbox: true, checked: hideScheduled, action: () => select(() => setHideScheduled(!hideScheduled))},
      ]} />}
    </header>
    <ActivityRuns key={`${filter}:${hideScheduled}`} active={activity} filter={filter} hideScheduled={hideScheduled} />
    {!activity && <ActivityFollows draft={draft} setDraft={setDraft} addFollow={addFollow} />}
  </section>
}
