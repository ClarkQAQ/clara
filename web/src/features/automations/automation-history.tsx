import { t } from '../../shared/i18n'
import { useEffect } from 'react'
import { api } from '../../shared/api/api'
import { formatAccountTime } from '../../shared/lib/account-time'
import { usePreferences } from '../../shared/preferences/preferences-context'
import { Pager, usePagination } from '../../shared/ui/forms/table'
import { PanelStatus, usePanel } from '../../shared/ui/forms/panels'

const historyStates: Record<string,string> = {
  get pending() { return t('automations.delivery.pending') },
  get delivered() { return t('automations.delivery.done') },
  get queued() { return t('common.state.queued') },
  get running() { return t('common.state.running') },
  get stopping() { return t('common.state.stopping') },
  get completed() { return t('common.state.completed') },
  get interrupted() { return t('common.state.interrupted') },
  get stopped() { return t('common.state.stopped') },
  get failed() { return t('common.state.failed') },
}

export function AutomationHistory({ id, latest }: { id: string; latest?: string }) {
  const {timezone} = usePreferences()
  const page = usePagination('')
  const history = usePanel(signal => api.listAutomationRuns({automationId:id,before:page.cursor},{signal}), [id, page.cursor, latest].join('|'))
  const refresh = history.refresh
  useEffect(() => {
    if (page.cursor) return
    const timer = window.setInterval(() => { if (!document.hidden) void refresh(true) }, 5000)
    return () => window.clearInterval(timer)
  }, [refresh,page.cursor])
  return <section className="automation-inbox automation-history">
    <h2>{t('automations.history.title')}</h2>
    <PanelStatus busy={history.busy} error={history.error} refresh={() => void refresh()} />
    {history.data && <><ul className="tick-list">{history.data.runs.map(run => <li className="tick-row" key={run.id}>
      <time>{formatAccountTime(run.scheduledAt,timezone)}</time><span>{historyStates[run.state] ?? run.state}</span>
    </li>)}</ul>
    {!history.data.runs.length && <p className="subtle">{t('automations.history.empty')}</p>}
    <Pager previous={page.previous} next={history.data.nextBefore ? () => page.next(history.data!.nextBefore) : undefined} /></>}
  </section>
}
