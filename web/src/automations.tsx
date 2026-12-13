import { CalendarCheck, ListFilter, X } from 'lucide-react'
import { useCallback, useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react'
import type { MessageInitShape } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { api, apiURL } from './api'
import { accountDate, clockTime, formatAccountTime, shortDateTime } from './account-time'
import { ConfirmAction, Dialog, type ConfirmActionOptions } from './dialog'
import { useErrorReporter } from './error-provider'
import { DisplayError, errorMessage, isFormError, storedErrorMessage } from './errors'
import { RoundedTextarea } from './form-controls'
import {
  CheckIcon, ChevronDownIcon, ChevronRightIcon, ClockIcon, CopyIcon, DotsIcon,
  EditIcon, EyeIcon, EyeOffIcon, PauseIcon, PlayIcon, PlusIcon, RefreshIcon, TrashIcon,
} from './openai-icons'
import { EditDialog, field, Pager, PanelStatus, usePanel, usePagination } from './panels'
import { usePersonalAgentName } from './personal-agent-name'
import { usePreferences } from './preferences'
import { SettingsDisclosure, SettingsDisclosureChevron } from './settings-components'
import { SidebarMenu, type SidebarMenuItem } from './sidebar-menu'
import { TooltipButton } from './tooltip'
import { WorkspaceCreateButton, WorkspacePageHeader, WorkspacePageSearch } from './workspace-page'
import { AutomationSchema, type Automation, type AutomationMessage, type ListAutomationMessagesResponse } from './rpc/cloud/v1/integrations_pb'
import './automations.css'

type AutomationInput = MessageInitShape<typeof AutomationSchema>

export type AutomationDraft = Pick<Automation, 'title' | 'expression' | 'prompt'> &
  Partial<Pick<Automation, 'id' | 'enabled'>> & { trigger?: AutomationInput['trigger'] }

type TriggerKind = NonNullable<Automation['trigger']['case']>
const triggerLabels: Record<TriggerKind, string> = { cron: '定时', inbox: '收件箱', imap: 'IMAP 邮件' }

function nextRunLabel(value: bigint, timezone: string) {
  if (!value) return '未安排'
  const now = accountDate(Date.now(), timezone)
  const date = accountDate(value, timezone)
  const day = date.equals(now) ? '今天' : date.equals(now.add({days: 1})) ? '明天' : ''
  return day ? `${day} ${formatAccountTime(value, timezone, {...clockTime, hourCycle: 'h23'})}` : formatAccountTime(value, timezone, shortDateTime)
}

const presets: (AutomationDraft & { icon: string })[] = [
  {
    title: '每日简报', icon: '📰',
    prompt: '每天汇总我关注的事项和待跟进的工作。',
    expression: '0 9 * * *',
  },
  {
    title: '检查待办', icon: '📋',
    prompt: '检查尚未完成的任务，列出下一步和需要我确认的问题。',
    expression: '0 9 * * 1-5',
  },
  {
    title: '整理文件', icon: '🗂️',
    prompt: '查看资料空间的近期文件，列出需要归类的文件。',
    expression: '0 16 * * 5',
  },
  {
    title: '每周回顾', icon: '📆',
    prompt: '整理本周已完成的工作、未解决的问题和下周计划。',
    expression: '0 16 * * 5',
  },
  {
    title: '进度检查', icon: '📊',
    prompt: '回顾最近的 Agent 会话，汇总工作进度和阻塞。',
    expression: '0 12 * * 1-5',
  },
  {
    title: '准备下周', icon: '🗓️',
    prompt: '根据近期任务给出下周的工作安排建议。',
    expression: '0 17 * * 0',
  },
  {
    title: '处理系统告警', icon: '🔔',
    prompt: '收到系统告警后，汇总异常现象和已知影响，列出需要跟进的事项。',
    expression: '',
    trigger: { case: 'inbox', value: {} },
  },
  {
    title: '整理新邮件', icon: '📧',
    prompt: '收到新邮件后，概述邮件内容，列出需要回复或跟进的事项。',
    expression: '',
    trigger: { case: 'imap', value: {} },
  },
]

function emptyAutomationDraft(): AutomationDraft {
  return { title: '', prompt: '', expression: '' }
}

export function useAutomations(enabled: boolean, onDelete: (id: string) => void) {
  const report = useErrorReporter()
  const [items, setItems] = useState<Automation[]>([])
  const [busy, setBusy] = useState(false)
  const [loaded, setLoaded] = useState(false)
  const [loadError, setLoadError] = useState('')
  const [confirmation, setConfirmation] = useState<ConfirmActionOptions>()
  const [latestRun, setLatestRun] = useState<{ rule: string; id: string }>()
  const pending = useRef(false)
  const runRequests = useRef(new Map<string, string>())
  const revision = useRef(0)
  const refresh = useCallback(async () => {
    const current = ++revision.current
    setLoadError('')
    try {
      const result = await api.listAutomations({})
      if (current === revision.current) {
        setItems(result.automations)
        setLoaded(true)
      }
    } catch (error) {
      if (current === revision.current) setLoadError(errorMessage(error))
      throw error
    }
  }, [])
  useEffect(() => {
    if (enabled) void refresh().catch(report)
  }, [enabled, refresh, report])

  function put(item: Automation) {
    revision.current++
    setItems(previous => [...previous.filter(entry => entry.id !== item.id), item]
      .sort((a, b) => a.title.localeCompare(b.title) || a.id.localeCompare(b.id)))
  }

  async function perform(action: () => Promise<void>) {
    if (pending.current) return
    pending.current = true
    setBusy(true)
    try {
      await action()
    } catch (reason) {
      report(reason)
    } finally {
      pending.current = false
      setBusy(false)
    }
  }

  function toggle(item: Automation) {
    return perform(async () => {
      const result = await api.putAutomation({ automation: { ...item, enabled: !item.enabled } })
      if (result.automation) put(result.automation)
      void refresh().catch(report)
    })
  }

  function run(item: Automation) {
    return perform(async () => {
      const requestId = runRequests.current.get(item.id) ?? crypto.randomUUID()
      runRequests.current.set(item.id, requestId)
      const result = await api.runAutomationNow({ automationId: item.id, requestId })
      runRequests.current.delete(item.id)
      setLatestRun({ rule: item.id, id: result.id })
    })
  }

  function remove(item: Automation) {
    setConfirmation({
      title: '删除自动化',
      description: `删除「${item.title}」后，这条规则将停止触发${item.trigger.case === 'inbox' || item.trigger.case === 'imap' ? '，收件箱里的消息也会删除。' : '。'}`,
      label: '删除任务',
      danger: true,
      run: async () => {
        await api.deleteAutomation({ id: item.id })
        revision.current++
        setItems(previous => previous.filter(entry => entry.id !== item.id))
        runRequests.current.delete(item.id)
        onDelete(item.id)
        await refresh().catch(report)
      },
    })
  }

  return { items, loaded, loadError, refresh, put, remove, toggle, run, busy, latestRun, confirmation, setConfirmation }
}

type AutomationStore = ReturnType<typeof useAutomations>

function AutomationMenu({ item, label, store, edit }: {
  item: Automation; label: string; store: AutomationStore; edit: () => void;
}) {
  const [anchor, setAnchor] = useState<HTMLButtonElement>()

  function action(run: () => void) {
    return () => {
      setAnchor(undefined)
      anchor?.focus({ preventScroll: true })
      run()
    }
  }

  const items: SidebarMenuItem[] = [
    { id: 'toggle', label: item.enabled ? '暂停' : '继续', icon: item.enabled ? <PauseIcon /> : <PlayIcon />, action: action(() => void store.toggle(item)) },
  ]
  if ((item.trigger.case ?? 'cron') === 'cron') {
    items.push({ id: 'run', label: '立即运行', icon: <PlayIcon />, action: action(() => void store.run(item)) })
  }
  items.push({ id: 'edit', label: '编辑', icon: <EditIcon />, action: action(edit) })
  items.push({ id: 'delete', label: '删除', icon: <TrashIcon />, danger: true, separated: true, action: action(() => store.remove(item)) })

  return <>
    <TooltipButton className="icon automation-rule-menu" label={label} tooltip="任务选项" aria-haspopup="menu"
      aria-expanded={!!anchor} disabled={store.busy} onClick={event => setAnchor(anchor ? undefined : event.currentTarget)}>
      <DotsIcon />
    </TooltipButton>
    {anchor && <SidebarMenu anchor={anchor} close={() => setAnchor(undefined)} label={label} items={items} />}
  </>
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
      {trigger !== 'cron' && <>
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
      <AutomationHistory key={item.id} id={item.id} latest={store.latestRun?.rule === item.id ? store.latestRun.id : undefined} />
      {trigger === 'cron' && <Disclosure title="任务设置" className="automation-schedule-details">
        <div className="automation-metadata">
          <div className="automation-meta-row"><span>任务内容</span><p>{item.prompt}</p></div>
          <div className="automation-meta-row"><span>运行时间</span><code>{item.trigger.case === 'cron' ? item.trigger.value.expression : item.expression}</code></div>
        </div>
      </Disclosure>}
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

const historyStates: Record<string,string> = {
  pending:'等待投递', delivered:'已投递', queued:'已排队', running:'运行中', stopping:'停止中',
  completed:'已完成', interrupted:'已中断', stopped:'已停止', failed:'失败',
}

function AutomationHistory({ id, latest }: { id: string; latest?: string }) {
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
    <h2>历史运行记录</h2>
    <PanelStatus busy={history.busy} error={history.error} refresh={() => void refresh()} />
    {history.data && <><ul className="tick-list">{history.data.runs.map(run => <li className="tick-row" key={run.id}>
      <time>{formatAccountTime(run.scheduledAt,timezone)}</time><span>{historyStates[run.state] ?? run.state}</span>
    </li>)}</ul>
    {!history.data.runs.length && <p className="subtle">尚未运行</p>}
    <Pager previous={page.previous} next={history.data.nextBefore ? () => page.next(history.data!.nextBefore) : undefined} /></>}
  </section>
}

function AutomationEditor({ draft, item, close, save, toggle, toggling }: {
  draft: AutomationDraft; item?: Automation; close: () => void; save: (automation: AutomationInput, imapPassword?: string) => Promise<void>;
  toggle: (item: Automation) => Promise<void>; toggling: boolean;
}) {
  const report = useErrorReporter()
  const [kind, setKind] = useState<TriggerKind>(draft.trigger?.case ?? 'cron')
  const imap = draft.trigger?.case === 'imap' ? draft.trigger.value : undefined
  const [host, setHost] = useState(imap?.host ?? '')
  const [port, setPort] = useState(String(imap?.port || 993))
  const [username, setUsername] = useState(imap?.username ?? '')
  const [error, setError] = useState('')
  const [saving, setSaving] = useState(false)
  const pending = useRef(false)
  const passwordRequired = !imap?.hasPassword || host.trim().toLowerCase() !== imap.host ||
    Number(port) !== imap.port || username.trim() !== imap.username

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending.current || toggling) return
    const data = new FormData(event.currentTarget)
    const automation: AutomationInput = {
      id: draft.id, title: field(data, 'title'), prompt: field(data, 'prompt'), enabled: item?.enabled ?? draft.enabled ?? true,
    }
    switch (kind) {
      case 'cron':
        automation.trigger = { case: 'cron', value: { expression: field(data, 'expression') } }
        break
      case 'inbox':
        automation.trigger = { case: 'inbox', value: {} }
        break
      case 'imap':
        automation.trigger = { case: 'imap', value: {
          host: host.trim(), port: Number(port), username: username.trim(), mailbox: field(data, 'mailbox'),
        } }
        break
    }
    pending.current = true
    setError('')
    setSaving(true)
    try {
      await save(automation, kind === 'imap' ? String(data.get('password') ?? '') : undefined)
      close()
    } catch (reason) {
      if (isFormError(reason)) setError(errorMessage(reason))
      else report(reason)
    } finally {
      pending.current = false
      setSaving(false)
    }
  }

  return <Dialog title={draft.id ? '编辑任务' : '新建任务'} className="automation-editor" close={close} closeDisabled={saving}>
    <form className="automation-editor-form" onSubmit={event => void submit(event)}>
      <div className="automation-editor-scroll">
        <fieldset className="work-form panel-edit" disabled={saving}>
          <div className="automation-editor-groups">
            <div className="automation-editor-fields">
              <label>名称<input name="title" required defaultValue={draft.title} /></label>
              <label>任务内容<RoundedTextarea name="prompt" required defaultValue={draft.prompt} rows={4} /></label>
            </div>
            <div className="automation-editor-group">
              {draft.id ? <div className="automation-editor-kind"><span>触发方式</span><span>{triggerLabels[kind]}</span></div>
                : <label><span>触发方式</span><select aria-label="触发方式" value={kind} onChange={event => setKind(event.target.value as TriggerKind)}>
                  {Object.entries(triggerLabels).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
                </select></label>}
              {kind === 'cron' && <label><span>Cron 表达式（默认 UTC）</span><input name="expression" required maxLength={120}
                defaultValue={draft.trigger?.case === 'cron' ? draft.trigger.value.expression : draft.expression} placeholder="0 9 * * 1-5" /></label>}
              {kind === 'imap' && <>
                <label><span>IMAP 主机</span><input name="host" required value={host} onChange={event => setHost(event.target.value)} placeholder="imap.example.com" /></label>
                <label><span>账号</span><input name="username" autoComplete="off" required value={username} onChange={event => setUsername(event.target.value)} /></label>
                <label><span>{passwordRequired ? '应用密码' : '应用密码（可选）'}</span>
                  <input type="password" name="password" required={passwordRequired} autoComplete="new-password"
                    placeholder="密码或应用专用密码" /></label>
              </>}
            </div>
            {kind === 'imap' && <SettingsDisclosure title="高级" className="automation-advanced">
              <div className="automation-editor-group">
                <label><span>端口</span><input name="port" type="number" min={1} max={65535} required value={port}
                  onChange={event => setPort(event.target.value)} onInvalid={event => {
                    const details = event.currentTarget.closest('details')
                    if (details) details.open = true
                  }} /></label>
                <label><span>邮箱文件夹</span><input name="mailbox" defaultValue={imap?.mailbox || 'INBOX'} /></label>
              </div>
            </SettingsDisclosure>}
          </div>
          {error && <p className="error" role="alert">{error}</p>}
        </fieldset>
      </div>
      <div className="dialog-actions automation-editor-actions">
        {item && <button type="button" className="chip" disabled={saving || toggling}
          onClick={() => void toggle(item)}>{item.enabled ? '暂停' : '继续'}</button>}
        <button className="primary" disabled={saving || toggling}>{saving ? '正在保存…' : '保存任务'}</button>
      </div>
    </form>
  </Dialog>
}

function Disclosure({ title, children, className }: { title: string; children: ReactNode; className?: string }) {
  return <details className={'automation-disclosure ' + (className ?? '')}>
    <summary><ChevronRightIcon />{title}</summary>
    {children}
  </details>
}

function CopyField({ label, value, copyLabel }: { label: string; value: string; copyLabel: string }) {
  const input = useRef<HTMLInputElement>(null)
  const [copiedValue, setCopiedValue] = useState('')

  async function copy() {
    try {
      await navigator.clipboard.writeText(value)
      setCopiedValue(value)
    } catch {
      input.current?.focus()
      input.current?.select()
    }
  }

  const copied = copiedValue === value
  return <div className="automation-copy-field">
    <input aria-label={label} ref={input} readOnly value={value} onFocus={event => event.currentTarget.select()} />
    <button type="button" className="chip" onClick={() => void copy()}>
      {copied ? <CheckIcon /> : <CopyIcon />}{copied ? '已复制' : copyLabel}
    </button>
  </div>
}

function InboxEndpoint({ automationId, confirm }: { automationId: string; confirm: (action: ConfirmActionOptions) => void }) {
  const [open, setOpen] = useState(false)
  const address = apiURL('/automations/' + encodeURIComponent(automationId) + '/inbox').href
  const example = [
    "curl '" + address + "' \\",
    "  -H 'Authorization: Bearer YOUR_INBOX_TOKEN' \\",
    "  -H 'Content-Type: application/json' \\",
    "  -H 'Idempotency-Key: build-42' \\",
    '  --data \'' + JSON.stringify({ topic: 'ci.build', subject: '构建完成', body: '构建 #42 已通过' }) + '\'',
  ].join('\n')
  return <><div className="automation-meta-row automation-endpoint">
    <span>收件地址</span>
    <div className="automation-address-actions">
      <CopyField label="收件地址" value={address} copyLabel="复制地址" />
      <button type="button" className="automation-disclosure-button" aria-expanded={open} aria-controls="automation-api-help" onClick={() => setOpen(!open)}>
        API 用法<SettingsDisclosureChevron />
      </button>
    </div>
    <div id="automation-api-help" className="automation-api" hidden={!open}>
      <p>向收件地址发送 POST 请求。请求体支持最多 64 KiB 的有效 JSON。填写 <code>subject</code>（标题）、<code>topic</code>（主题）和 <code>body</code>（正文）可在收件箱中显示对应信息。</p>
      <pre><code>{example}</code></pre>
      <p>HTTP 202 返回消息 <code>id</code>。重试同一条消息时，复用可选的 <code>Idempotency-Key</code> 可避免重复触发。规则暂停时返回 HTTP 409。</p>
    </div>
  </div><InboxCredential automationId={automationId} confirm={confirm} /></>
}

function InboxCredential({ automationId, confirm }: { automationId: string; confirm: (action: ConfirmActionOptions) => void }) {
  const report = useErrorReporter()
  const [credential, setCredential] = useState<{ token: string; error?: string }>()
  const [visible, setVisible] = useState(false)
  const [copied, setCopied] = useState(false)
  const reading = useRef<AbortController>(undefined)
  const copyRevision = useRef(0)

  useEffect(() => {
    const request = new AbortController()
    reading.current = request
    void api.getAutomationInboxToken({ automationId }, { signal: request.signal }).then(result => {
      if (!request.signal.aborted) setCredential(result)
    }).catch(reason => {
      if (request.signal.aborted) return
      const error = ConnectError.from(reason).code === Code.FailedPrecondition
        ? '令牌无法读取，重置后可查看'
        : '读取失败，请刷新后重试'
      setCredential({ token: '', error })
    })
    return () => request.abort()
  }, [automationId])

  function reset() {
    confirm({
      title: '重置收件令牌',
      description: '重置后旧令牌会立即失效，请更新向该地址发消息的系统。',
      label: '重置令牌',
      run: async () => {
        const result = await api.rotateAutomationInboxToken({ automationId })
        reading.current?.abort()
        copyRevision.current++
        setCredential(result)
        setVisible(false)
        setCopied(false)
      },
    })
  }

  async function copy(token: string) {
    const revision = ++copyRevision.current
    try {
      await navigator.clipboard.writeText(token)
      if (revision === copyRevision.current) setCopied(true)
    } catch {
      if (revision === copyRevision.current) report(new DisplayError('复制失败，请显示令牌后手动复制。'))
    }
  }

  const token = credential?.token
  const placeholder = credential ? credential.error ?? '原令牌继续有效，重置后可查看' : '正在读取令牌…'
  return <div className="automation-meta-row automation-token-row">
    <span>收件令牌</span>
    <div className="automation-token-actions">
      <div className="automation-token-field">
        <input aria-label="收件令牌" type={visible ? 'text' : 'password'} readOnly autoComplete="off" spellCheck={false}
          value={token ?? ''} placeholder={token ? undefined : placeholder} />
        <TooltipButton className="icon" label={visible ? '隐藏令牌' : '显示令牌'} disabled={!token}
          onClick={() => setVisible(!visible)}>
          {visible ? <EyeOffIcon /> : <EyeIcon />}
        </TooltipButton>
      </div>
      <button type="button" className="chip" aria-label="复制令牌" disabled={!token} onClick={() => { if (token) void copy(token) }}>
        {copied ? <CheckIcon /> : <CopyIcon />}{copied ? '已复制' : '复制令牌'}
      </button>
      <button type="button" className="chip" onClick={event => {
        event.currentTarget.focus({ preventScroll: true })
        reset()
      }}>重置令牌</button>
    </div>
  </div>
}

function useAutomationInbox(automationId: string, before: bigint) {
  const report = useErrorReporter()
  const [snapshot, setSnapshot] = useState<{ before: bigint; value: ListAutomationMessagesResponse }>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(true)
  const refresh = useRef<() => void>(undefined)

  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    let timer: number | undefined
    let pending = false
    let refreshQueued = false
    let unread = false

    async function load(quiet = false) {
      window.clearTimeout(timer)
      if (signal.aborted) return
      if (pending) {
        if (!quiet) refreshQueued = true
        return
      }
      pending = true
      if (!quiet) {
        setBusy(true)
        setError('')
      }
      try {
        const value = await api.listAutomationMessages({ automationId, before }, { signal, timeoutMs: 8000 })
        if (!signal.aborted) {
          unread = value.messages.some(message => !message.readByClara)
          setSnapshot({ before, value })
          setError('')
        }
      } catch (reason) {
        if (!signal.aborted && !quiet) {
          setError('读取失败，请重试')
          report(reason)
        }
      } finally {
        pending = false
        if (!signal.aborted) {
          if (refreshQueued) {
            refreshQueued = false
            void load()
          } else {
            if (!quiet) setBusy(false)
            if (unread && !document.hidden) timer = window.setTimeout(() => void load(true), 2000)
          }
        }
      }
    }

    function onVisibilityChange() {
      if (document.hidden) window.clearTimeout(timer)
      else if (unread) void load(true)
    }

    refresh.current = () => void load()
    document.addEventListener('visibilitychange', onVisibilityChange)
    void load()
    return () => {
      controller.abort()
      window.clearTimeout(timer)
      document.removeEventListener('visibilitychange', onVisibilityChange)
    }
  }, [automationId, before, report])

  return {
    data: snapshot?.before === before ? snapshot.value : undefined,
    error, busy,
    refresh: () => refresh.current?.(),
  }
}

function AutomationMessages({ item, readOnly, refreshAutomation }: {
  item: Automation; readOnly: boolean; refreshAutomation?: () => Promise<void>;
}) {
  const report = useErrorReporter()
  const personalAgentName = usePersonalAgentName()
  const pagination = usePagination(0n)
  const panel = useAutomationInbox(item.id, pagination.cursor)
  const [open, setOpen] = useState('')
  const [add, setAdd] = useState(false)
  const [removed, setRemoved] = useState<ReadonlySet<string>>(() => new Set())
  const [confirmation, setConfirmation] = useState<ConfirmActionOptions>()
  const [notice, setNotice] = useState<'added' | 'removed' | 'canceled'>()
  const noticeText = {
    added: `消息已添加，并加入 ${personalAgentName} 的执行队列。`,
    removed: '消息已删除。',
    canceled: '消息已删除，待执行任务已取消。',
  }
  const messages = panel.data?.messages.filter(message => !removed.has(message.id)) ?? []

  function refresh(checkRule = false) {
    if (pagination.cursor) pagination.reset()
    else void panel.refresh()
    if (checkRule && refreshAutomation) void refreshAutomation().catch(report)
  }

  function remove(message: AutomationMessage) {
    setConfirmation({
      title: '删除消息',
      description: `删除「${messageSubject(message)}」后，尚未交给 ${personalAgentName} 的执行将取消。已经交给 ${personalAgentName} 的执行将继续。`,
      label: '删除消息',
      danger: true,
      run: async () => {
        const result = await api.deleteAutomationMessage({ automationId: item.id, messageId: message.id })
        setRemoved(previous => new Set(previous).add(message.id))
        setOpen(previous => previous === message.id ? '' : previous)
        setNotice(result.deliveryCancelled ? 'canceled' : 'removed')
      },
    })
  }

  return <section className="automation-inbox" aria-label="收件箱">
    <header className="automation-message-heading">
      <h2>收件箱</h2>
      <div className="automation-inbox-actions">
        <button type="button" className="chip" aria-label="刷新收件箱" disabled={panel.busy}
          onClick={() => refresh(true)}><RefreshIcon />刷新</button>
        {!readOnly && <button type="button" className="primary inline" disabled={!item.enabled}
          onClick={() => setAdd(true)}><PlusIcon />添加消息</button>}
      </div>
    </header>
    {notice && <p role="status" className="automation-notice">{noticeText[notice]}</p>}
    {(panel.error || !panel.data) && <PanelStatus {...panel} />}
    {panel.data && <>
      {messages.length ? <>
        <div className="automation-message-columns" aria-hidden="true">
          <span>标题</span><span>主题</span><span>接收时间</span><span>状态</span><span />
        </div>
        <ul className="automation-messages">{messages.map(message => <AutomationMessageRow key={message.id} message={message}
          open={open === message.id} toggle={() => setOpen(current => current === message.id ? '' : message.id)}
          remove={readOnly ? undefined : () => remove(message)} />)}</ul>
      </> : !panel.error && <p className="automation-message-empty subtle">还没有收到消息。</p>}
      <Pager previous={pagination.previous} next={panel.data.nextBefore ? () => pagination.next(panel.data!.nextBefore) : undefined} />
    </>}
    {!readOnly && add && <AddMessageDialog automationId={item.id} close={() => setAdd(false)} added={() => {
      setNotice('added')
      refresh()
    }} />}
    {confirmation && <ConfirmAction action={confirmation} close={() => setConfirmation(undefined)} />}
  </section>
}

function AddMessageDialog({ automationId, close, added }: { automationId: string; close: () => void; added: () => void }) {
  const attempt = useRef<{ data: string; id: string; promise?: Promise<void> }>(undefined)
  return <EditDialog title="添加消息" close={close} submit="添加" save={data => {
    const input = { subject: field(data, 'subject'), topic: field(data, 'topic'), body: field(data, 'body') }
    if (!input.body) throw new DisplayError('请输入正文')
    const content = JSON.stringify(input)
    if (attempt.current?.data === content && attempt.current.promise) return attempt.current.promise
    const requestId = attempt.current?.data === content ? attempt.current.id : crypto.randomUUID()
    const current: NonNullable<typeof attempt.current> = { data: content, id: requestId }
    const promise = api.addAutomationMessage({ automationId, requestId, ...input }).then(() => added()).finally(() => {
      if (attempt.current === current) attempt.current.promise = undefined
    })
    current.promise = promise
    attempt.current = current
    return promise
  }}>
    <label>标题<input name="subject" /></label>
    <label>主题<input name="topic" /></label>
    <label>正文<RoundedTextarea name="body" required rows={5} /></label>
  </EditDialog>
}

const messageDateFormat: Intl.DateTimeFormatOptions = {
  year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23',
}

function messageSubject(message: AutomationMessage) {
  return message.subject || '（无标题）'
}

function AutomationMessageRow({ message, open, toggle, remove }: {
  message: AutomationMessage; open: boolean; toggle: () => void; remove?: () => void;
}) {
  const {timezone} = usePreferences()
  const detailsId = 'automation-message-' + message.id
  const subject = messageSubject(message)
  const received = new Date(Number(message.receivedAt))

  return <li className="automation-message-entry">
    <div className="automation-message" data-unread={!message.readByClara}>
      <button type="button" className="automation-message-subject" aria-label={subject} aria-expanded={open}
        aria-controls={detailsId} onClick={toggle}>{subject}</button>
      <span className="automation-message-topic" title={message.topic || undefined}>
        <span className="automation-message-topic-label">主题 </span><span>{message.topic || '—'}</span>
      </span>
      <time dateTime={received.toISOString()}>{formatAccountTime(received, timezone, messageDateFormat)}</time>
      <span className="automation-message-status">{message.readByClara ? '已读' : '未读'}</span>
      <div className="automation-message-actions">
        {remove && <TooltipButton className="icon" label={'删除消息 ' + subject} tooltip="删除消息" onClick={remove}><TrashIcon /></TooltipButton>}
        <TooltipButton className="icon" label={(open ? '收起消息 ' : '展开消息 ') + subject} tooltip={open ? '收起' : '展开'}
          aria-expanded={open} aria-controls={detailsId} onClick={toggle}>
          <ChevronDownIcon className={open ? 'automation-chevron-up' : undefined} />
        </TooltipButton>
      </div>
    </div>
    <div id={detailsId} className="automation-message-body" hidden={!open}>
      {!!message.body && <pre aria-label="正文">{message.body}</pre>}
      {message.bodyStatus === 'truncated' && <p className="subtle">正文已截断。</p>}
      {message.bodyStatus === 'unavailable' && <p className="subtle">无法读取正文。</p>}
      {message.rawJson && <Disclosure title="原始 JSON"><pre>{message.rawJson}</pre></Disclosure>}
      {!message.body && !message.bodyStatus && !message.rawJson && <p className="subtle">正文为空。</p>}
    </div>
  </li>
}
