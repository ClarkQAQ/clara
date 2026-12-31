import { usePageChange } from '../../../web/src/shared/api/page-events'
import { t } from '../../../web/src/shared/i18n'
import { api } from '../../../web/src/shared/api/api'
import { formatAccountTime } from '../../../web/src/shared/lib/account-time'
import { usePreferences } from '../../../web/src/shared/preferences/preferences-context'
import { Pager, usePagination } from '../../../web/src/shared/ui/forms/table'
import { PanelStatus, usePanel } from '../../../web/src/shared/ui/forms/panels'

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

export function AutomationHistory({ id }: { id: string }) {
  const {timezone} = usePreferences()
  const page = usePagination('')
  const history = usePanel(signal => api.listAutomationRuns({automationId:id,before:page.cursor},{signal}), [id, page.cursor].join('|'))
  const refresh = history.refresh
  usePageChange(['automation-runs', 'automation-inbox'], () => void refresh(true))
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
