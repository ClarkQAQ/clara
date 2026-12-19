import { CalendarCheck, ListFilter, X } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import type { Automation } from '../../rpc/cloud/v1/integrations_pb'
import { api } from '../../shared/api/api'
import { useErrorReporter } from '../../shared/errors/error-provider'
import { storedErrorMessage } from '../../shared/errors/errors'
import { accountDate, clockTime, formatAccountTime, shortDateTime } from '../../shared/lib/account-time'
import { usePreferences } from '../../shared/preferences/preferences-context'
import { ConfirmAction } from '../../shared/ui/dialog'
import { PanelStatus } from '../../shared/ui/forms/panels'
import { ClockIcon, EditIcon } from '../../shared/ui/openai-icons'
import { SidebarMenu } from '../../shared/ui/sidebar-menu'
import { TooltipButton } from '../../shared/ui/tooltip'
import { WorkspaceCreateButton, WorkspacePageHeader, WorkspacePageSearch } from '../../shared/ui/workspace-page'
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
  if (!value) return '未安排'
  const now = accountDate(Date.now(), timezone)
  const date = accountDate(value, timezone)
  const day = date.equals(now) ? '今天' : date.equals(now.add({days: 1})) ? '明天' : ''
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
  const imapError = imap && storedErrorMessage(imap.errorDetail, imap.error, '无法检查 IMAP 新邮件，稍后将重试')

  const [query,setQuery] = useState('')
  const [filter,setFilter] = useState('all')
  const [filterAnchor,setFilterAnchor] = useState<HTMLButtonElement>()
  const heading = useRef<HTMLHeadingElement>(null)
  const list = useRef<HTMLDivElement>(null)
  const detailHeading = useRef<HTMLHeadingElement>(null)
  const selectedID = item?.id
  const filters = [{ id:'all', label:'全部' }, { id:'enabled', label:'已启用' }, { id:'paused', label:'已暂停' }]
  const visible = store.items.filter(rule =>
    (filter === 'all' || (!viewPlans && rule.enabled) === (filter === 'enabled')) &&
    (rule.title + ' ' + rule.prompt).toLocaleLowerCase().includes(query.trim().toLocaleLowerCase()))
  useEffect(() => {
    if (selectedID) detailHeading.current?.focus({preventScroll: true})
  }, [selectedID])

  function closeDetail() {
    const selected = list.current?.querySelector<HTMLButtonElement>('button[aria-pressed="true"]')
    pick('')
    requestAnimationFrame(() => (selected ?? heading.current)?.focus({preventScroll: true}))
  }

  return <section className="workspace-page automation-workspace" data-detail={!!item || undefined} aria-label="自动化">
    <div className="automation-list-pane">
      <WorkspacePageHeader heading={<h1 ref={heading} tabIndex={-1}>自动化</h1>} actions={<>
        <TooltipButton className="icon" label="筛选自动化" aria-haspopup="menu" aria-expanded={!!filterAnchor}
          onClick={event => setFilterAnchor(filterAnchor ? undefined : event.currentTarget)}><ListFilter aria-hidden="true" /></TooltipButton>
        <WorkspacePageSearch aria-label="搜索自动化" value={query} onChange={event => setQuery(event.target.value)} />
        {!viewPlans && <WorkspaceCreateButton onClick={() => edit(emptyAutomationDraft())}>添加</WorkspaceCreateButton>}
      </>} />
      {viewPlans && <div className="locked-chat-input">
        <span>当前套餐不含自动化</span>
        <button type="button" className="chip" onClick={viewPlans}>查看套餐</button>
      </div>}
      {filterAnchor && <SidebarMenu anchor={filterAnchor} close={() => setFilterAnchor(undefined)} label="筛选自动化" items={filters.map(f => ({
        ...f, checked: f.id === filter, action: () => { setFilter(f.id); setFilterAnchor(undefined) },
      }))} />}
      {!store.loaded ? <PanelStatus busy={!store.loadError} refresh={() => void store.refresh().catch(report)} error={store.loadError} /> : store.items.length || query || filter !== 'all' ? <div className="automation-rule-list" ref={list}>
        {visible.map(rule => {
          const kind = rule.trigger.case ?? 'cron'
          const state = viewPlans || !rule.enabled ? '已暂停' : kind === 'cron' ? nextRunLabel(rule.nextAt, timezone) : '已启用'
          return <button type="button" key={rule.id} aria-pressed={item?.id===rule.id} onClick={() => pick(rule.id)}>
            <strong>{rule.title}</strong><small>{state} · {triggerLabels[kind]}</small>
          </button>
        })}
        {!visible.length && <p className="subtle">没有匹配的任务</p>}
      </div> : !viewPlans && <div className="schedule-empty">
        <header className="automation-empty-heading"><CalendarCheck aria-hidden="true" /><h2>安排任务</h2></header>
        <div className="schedule-presets">{presets.map(preset => <button key={preset.title} type="button" onClick={() => edit(preset)}>
          <span aria-hidden="true">{preset.icon}</span><div><strong>{preset.title}</strong><small>{preset.prompt}</small></div>
        </button>)}</div>
      </div>}
    </div>
    {item && <div className="automation-detail">
      <header className="automation-detail-heading">
        {trigger === 'cron' && <ClockIcon className="automation-detail-icon" aria-hidden="true" />}
        <div className="automation-detail-title">
          <h2 ref={detailHeading} tabIndex={-1}>{item.title}</h2>
          <p>{viewPlans ? '已暂停' : trigger === 'cron' && item.enabled && item.nextAt ? `已安排 · 下次运行 ${nextRunLabel(item.nextAt, timezone)}` : `${item.enabled ? '已启用' : '已暂停'} · ${triggerLabels[trigger]}`}</p>
        </div>
        <div className="automation-detail-actions">
          {!viewPlans && <>
            <AutomationMenu item={item} label="任务选项" store={store} edit={() => edit(item)} />
            <TooltipButton className="icon" label="编辑任务" onClick={() => edit(item)}><EditIcon /></TooltipButton>
          </>}
          <TooltipButton className="icon" label="关闭详情" onClick={closeDetail}><X /></TooltipButton>
        </div>
      </header>
      {trigger === 'cron' ? <>
        <AutomationHistory key={item.id} id={item.id} latest={store.latestRun?.rule === item.id ? store.latestRun.id : undefined} />
        <Disclosure title="任务设置" className="automation-schedule-details">
          <div className="automation-metadata">
            <div className="automation-meta-row"><span>任务内容</span><p>{item.prompt}</p></div>
            <div className="automation-meta-row"><span>运行时间</span><code>{item.trigger.case === 'cron' ? item.trigger.value.expression : item.expression}</code></div>
          </div>
        </Disclosure>
      </> : <>
        <div className="automation-metadata">
          <div className="automation-meta-row"><span>任务内容</span><p>{item.prompt}</p></div>
          {!viewPlans && trigger === 'inbox' && <InboxEndpoint key={item.id} automationId={item.id} confirm={store.setConfirmation} />}
          {imap && <>
            <div className="automation-meta-row"><span>IMAP 服务器</span><p>{imap.host}:{imap.port}</p></div>
            <div className="automation-meta-row"><span>邮箱文件夹</span><p>{imap.username} · {imap.mailbox}</p></div>
            <div className="automation-meta-row"><span>最近检查</span><span>{formatAccountTime(imap.lastCheckedAt, timezone)}</span></div>
            {imapError && <div className="automation-meta-row"><span>收信错误</span><p className="danger">{imapError}</p></div>}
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
