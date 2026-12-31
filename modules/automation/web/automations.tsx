import { locale, t } from '../../../web/src/shared/i18n'
import { CalendarCheck, ListFilter, X } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import type { Automation } from '../../../web/src/rpc/cloud/v1/integrations_pb'
import { api } from '../../../web/src/shared/api/api'
import { useErrorReporter } from '../../../web/src/shared/errors/error-provider'
import { storedErrorMessage } from '../../../web/src/shared/errors/errors'
import { accountDate, clockTime, formatAccountTime, shortDateTime } from '../../../web/src/shared/lib/account-time'
import { usePreferences } from '../../../web/src/shared/preferences/preferences-context'
import { ConfirmAction } from '../../../web/src/shared/ui/dialog'
import { PanelStatus } from '../../../web/src/shared/ui/forms/panels'
import { ClockIcon, EditIcon } from '../../../web/src/shared/ui/openai-icons'
import { SidebarMenu } from '../../../web/src/shared/ui/sidebar-menu'
import { TooltipButton } from '../../../web/src/shared/ui/tooltip'
import { WorkspaceCreateButton, WorkspacePageHeader, WorkspacePageSearch } from '../../../web/src/shared/ui/workspace-page'
import { AutomationEditor } from './automation-editor'
import { AutomationHistory } from './automation-history'
import { AutomationMenu } from './automation-menu'
import { emptyAutomationDraft, presets } from './automation-presets'
import { Disclosure } from './disclosure'
import { AutomationMessages } from './inbox/automation-messages'
import { InboxEndpoint } from './inbox/inbox-access'
import { triggerLabels, type AutomationDraft, type AutomationStore } from './use-automations'
import './automations.css'

function nextRunLabel(value: bigint, timezone: string) {
  if (!value) return t('common.unscheduled')
  const now = accountDate(Date.now(), timezone)
  const date = accountDate(value, timezone)
  const day = date.equals(now) ? t('common.today') : date.equals(now.add({days: 1})) ? t('common.tomorrow') : ''
  return day ? `${day} ${formatAccountTime(value, timezone, {...clockTime, hourCycle: 'h23'})}` : formatAccountTime(value, timezone, shortDateTime)
}

export function AutomationsPage({ item, draft, edit, close, pick, store, viewPlans }: {
  viewPlans?: () => void;
  item?: Automation; draft?: AutomationDraft; edit: (value: AutomationDraft) => void; close: () => void;
  pick: (id: string) => void; store: AutomationStore;
}) {
  const {timezone} = usePreferences()
  const report = useErrorReporter()
  const trigger = item?.trigger.case ?? 'cron'
  const imap = item?.trigger.case === 'imap' ? item.trigger.value : undefined
  const imapError = imap && storedErrorMessage(imap.errorDetail, imap.error, t('automations.imap.checkFailed'))

  const [query,setQuery] = useState('')
  const [filter,setFilter] = useState('all')
  const [filterAnchor,setFilterAnchor] = useState<HTMLButtonElement>()
  const heading = useRef<HTMLHeadingElement>(null)
  const list = useRef<HTMLDivElement>(null)
  const detailHeading = useRef<HTMLHeadingElement>(null)
  const selectedID = item?.id
  const filters = [{ id:'all', label:t('common.all') }, { id:'enabled', label:t('automations.enabled') }, { id:'paused', label:t('common.state.paused') }]
  const visible = store.items.filter(rule =>
    (filter === 'all' || (!viewPlans && rule.enabled) === (filter === 'enabled')) &&
    (rule.title + ' ' + rule.prompt).toLocaleLowerCase(locale()).includes(query.trim().toLocaleLowerCase(locale())))
  useEffect(() => {
    if (selectedID) detailHeading.current?.focus({preventScroll: true})
  }, [selectedID])

  function closeDetail() {
    const selected = list.current?.querySelector<HTMLButtonElement>('button[aria-pressed="true"]')
    pick('')
    requestAnimationFrame(() => (selected ?? heading.current)?.focus({preventScroll: true}))
  }

  return <section className="workspace-page automation-workspace" data-detail={!!item || undefined} aria-label={t('automations.title')}>
    <div className="automation-list-pane">
      <WorkspacePageHeader heading={<h1 ref={heading} tabIndex={-1}>{t('automations.title')}</h1>} actions={<>
        <TooltipButton className="icon" label={t('automations.filter')} aria-haspopup="menu" aria-expanded={!!filterAnchor}
          onClick={event => setFilterAnchor(filterAnchor ? undefined : event.currentTarget)}><ListFilter aria-hidden="true" /></TooltipButton>
        <WorkspacePageSearch aria-label={t('automations.search')} value={query} onChange={event => setQuery(event.target.value)} />
        {!viewPlans && <WorkspaceCreateButton onClick={() => edit(emptyAutomationDraft())}>{t('common.add')}</WorkspaceCreateButton>}
      </>} />
      {viewPlans && <div className="locked-chat-input">
        <span>{t('automations.planRequired')}</span>
        <button type="button" className="chip" onClick={viewPlans}>{t('billing.plan.view')}</button>
      </div>}
      {filterAnchor && <SidebarMenu anchor={filterAnchor} close={() => setFilterAnchor(undefined)} label={t('automations.filter')} items={filters.map(f => ({
        ...f, checked: f.id === filter, action: () => { setFilter(f.id); setFilterAnchor(undefined) },
      }))} />}
      {!store.loaded ? <PanelStatus busy={!store.loadError} refresh={() => void store.refresh().catch(report)} error={store.loadError} /> : store.items.length || query || filter !== 'all' ? <div className="automation-rule-list" ref={list}>
        {visible.map(rule => {
          const kind = rule.trigger.case ?? 'cron'
          const state = viewPlans || !rule.enabled ? t('common.state.paused') : kind === 'cron' ? nextRunLabel(rule.nextAt, timezone) : t('automations.enabled')
          return <button type="button" key={rule.id} aria-pressed={item?.id===rule.id} onClick={() => pick(rule.id)}>
            <strong>{rule.title}</strong><small>{state} · {t(triggerLabels[kind])}</small>
          </button>
        })}
        {!visible.length && <p className="subtle">{t('automations.noMatch')}</p>}
      </div> : !viewPlans && <div className="schedule-empty">
        <header className="automation-empty-heading"><CalendarCheck aria-hidden="true" /><h2>{t('automations.schedule')}</h2></header>
        <div className="schedule-presets">{presets().map(preset => <button key={preset.title} type="button" onClick={() => edit(preset)}>
          <span aria-hidden="true">{preset.icon}</span><div><strong>{preset.title}</strong><small>{preset.prompt}</small></div>
        </button>)}</div>
      </div>}
    </div>
    {item && <div className="automation-detail">
      <header className="automation-detail-heading">
        {trigger === 'cron' && <ClockIcon className="automation-detail-icon" aria-hidden="true" />}
        <div className="automation-detail-title">
          <h2 ref={detailHeading} tabIndex={-1}>{item.title}</h2>
          <p>{viewPlans ? t('common.state.paused') : trigger === 'cron' && item.enabled && item.nextAt ? t('automations.nextTime', { time: nextRunLabel(item.nextAt, timezone) }) : `${item.enabled ? t('automations.enabled') : t('common.state.paused')} · ${t(triggerLabels[trigger])}`}</p>
        </div>
        <div className="automation-detail-actions">
          {!viewPlans && <>
            <AutomationMenu item={item} label={t('automations.options')} store={store} edit={() => edit(item)} />
            <TooltipButton className="icon" label={t('automations.edit')} onClick={() => edit(item)}><EditIcon /></TooltipButton>
          </>}
          <TooltipButton className="icon" label={t('automations.closeDetails')} onClick={closeDetail}><X /></TooltipButton>
        </div>
      </header>
      {trigger === 'cron' ? <>
        <AutomationHistory key={item.id} id={item.id} />
        <Disclosure title={t('automations.settings')} className="automation-schedule-details">
          <div className="automation-metadata">
            <div className="automation-meta-row"><span>{t('automations.prompt')}</span><p>{item.prompt}</p></div>
            <div className="automation-meta-row"><span>{t('automations.runTime')}</span><code>{item.trigger.case === 'cron' ? item.trigger.value.expression : item.expression}</code></div>
          </div>
        </Disclosure>
      </> : <>
        <div className="automation-metadata">
          <div className="automation-meta-row"><span>{t('automations.prompt')}</span><p>{item.prompt}</p></div>
          {!viewPlans && trigger === 'inbox' && <InboxEndpoint key={item.id} automationId={item.id} confirm={store.setConfirmation} />}
          {imap && <>
            <div className="automation-meta-row"><span>{t('automations.imap.server')}</span><p>{imap.host}:{imap.port}</p></div>
            <div className="automation-meta-row"><span>{t('automations.imap.folder')}</span><p>{imap.username} · {imap.mailbox}</p></div>
            <div className="automation-meta-row"><span>{t('automations.imap.lastChecked')}</span><span>{formatAccountTime(imap.lastCheckedAt, timezone)}</span></div>
            {imapError && <div className="automation-meta-row"><span>{t('automations.imap.error')}</span><p className="danger">{imapError}</p></div>}
          </>}
        </div>
        <AutomationMessages key={item.id} item={item} readOnly={!!viewPlans} refreshAutomation={imap ? store.refresh : undefined} />
      </>}
    </div>}
    {!viewPlans && draft && <AutomationEditor key={draft.id ?? 'new'} draft={draft} item={store.items.find(entry => entry.id === draft.id)}
      close={close} toggle={store.toggle} toggling={store.busy} save={async (automation, imapPassword) => {
      const result = await api.putAutomation({ automation, imapPassword })
      if (result.automation) {
        store.put(result.automation)
        pick(result.automation.id)
      }
      void store.refresh().catch(report)
    }} />}
    {store.confirmation && <ConfirmAction action={store.confirmation} close={() => store.setConfirmation(undefined)} />}
  </section>
}
