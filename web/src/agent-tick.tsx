import { useEffect, useRef, useState } from 'react'
import { api } from './api'
import { agentTickLabel } from './automation-sidebar'
import { ConfirmAction } from './dialog'
import { dateLabel, EditDialog, field, Pager, PanelStatus, RowActions, usePagination, usePanel } from './panels'
import type { AgentTickRun, TickSubscription } from './rpc/clara/v1/integrations_pb'

const states: Record<string, string> = {
  running: '执行中', discarded: '无更新', committed: '已提交', failed: '失败', interrupted: '已中断',
}

const reasons: Record<string, string> = {
  no_clues: '没有待查验的线索', no_sources: '未找到可核验的来源', no_changes: '原文没有变化', ignored: '已忽略',
  retained: '已留作参考', notified: '已生成通知', partial_source_failure: '部分来源未能读取',
  model_unavailable: '个人 Agent 的模型不可用', organization_failed: '个人 Agent 执行失败', execution_interrupted: '执行中断',
  agent_token_quota: '模型额度已用完', token_quota: '模型额度已用完', research_failed: '查验失败',
  decision_failed: '无法生成处理决定', timeout: '执行超时', agent_paused: '个人 Agent 已暂停', paused: '个人 Agent 已暂停',
  subscription_changed: '关注已变更', notification_failed: '无法发送通知', server_restarted: '服务重启',
}

const deliveryStates: Record<string, string> = {
  pending: '待发送', sending: '发送中', delivered: '已送达', read: '已读', interrupted: '待核对', canceled: '已取消',
  failed: '投递失败', quote_unavailable: '引用失败', attachment_unavailable: '附件发送失败',
}

function durationLabel(value: bigint) {
  if (value === 0n) return '0 毫秒'
  if (value % 3600000n === 0n) return `${value / 3600000n} 小时`
  if (value % 60000n === 0n) return `${value / 60000n} 分钟`
  if (value >= 1000n) return `${new Intl.NumberFormat('zh-CN', {maximumFractionDigits: 1}).format(Number(value) / 1000)} 秒`
  return `${value} 毫秒`
}

function TickRun({run}: {run: AgentTickRun}) {
  const duration = run.finishedAt - run.startedAt
  const summary = run.organizationSummary || reasons[run.organizationReason] || reasons[run.reason] || reasons[run.webReason]
  const deliveries = run.deliveries.length ? run.deliveries : run.notificationState
    ? [{messageId: run.id, channel: run.notificationChannel, state: run.notificationState}] : []
  return <li className="tick-run">
    <div className="tick-row">
      <div className="tick-run-time">
        <span>{dateLabel(run.startedAt || run.scheduledAt)}</span>
        <small>{run.trigger === 'subscription' ? '关注' : '定时'}
          {run.checked > 0 ? ` · 查验 ${run.checked} 项` : ''}
          {run.finishedAt && run.startedAt ? ' · ' + durationLabel(duration < 0n ? 0n : duration) : ''}</small>
      </div>
      <span className={run.state === 'failed' ? 'danger' : 'tick-run-status'}>{states[run.state] ?? run.state}</span>
    </div>
    {summary && <p className="tick-run-summary">{summary}</p>}
    {!!run.findings.length && <ul className="tick-findings">
      {run.findings.map((finding, index) => <li key={`${finding.url}:${index}`}>
        {finding.url ? <a href={finding.url} target="_blank" rel="noreferrer">{finding.title || finding.url}</a> : <strong>{finding.title}</strong>}
        {finding.summary && <p>{finding.summary}</p>}
      </li>)}
    </ul>}
    {!!deliveries.length && <ul className="tick-deliveries" aria-label="消息投递">
      {deliveries.map(({messageId, channel, state}) => <li key={messageId}>
        {[channel === 'Web' ? '网页聊天' : channel, deliveryStates[state] ?? '状态未知'].filter(Boolean).join(' · ')}
      </li>)}
    </ul>}
  </li>
}

export function AgentTickPage() {
  const pagination = usePagination(0n)
  const runs = usePanel(signal => api.listAgentTicks({before: pagination.cursor}, {signal}), String(pagination.cursor))
  const follows = usePanel(signal => api.listTickSubscriptions({}, {signal}))
  const [draft, setDraft] = useState<Partial<TickSubscription>>()
  const [removal, setRemoval] = useState<TickSubscription>()
  const add = useRef<HTMLButtonElement>(null)
  const refreshRuns = runs.refresh
  const refreshFollows = follows.refresh

  useEffect(() => {
    let timer: number
    let stopped = false
    async function poll() {
      if (!document.hidden) await Promise.all([refreshRuns(true), refreshFollows(true)])
      if (!stopped) timer = window.setTimeout(poll, 5000)
    }
    timer = window.setTimeout(poll, 5000)
    return () => {
      stopped = true
      window.clearTimeout(timer)
    }
  }, [refreshRuns, refreshFollows])

  async function refresh() {
    await Promise.all([refreshRuns(true), refreshFollows(true)])
  }

  const status = runs.data
  return <section className="library-page automation-page">
    <div className="automation-detail">
      <header className="library-heading automation-detail-heading">
        <div className="automation-detail-title"><h1>{agentTickLabel}</h1></div>
      </header>
      {status && <div className="automation-metadata">
        <div className="automation-meta-row"><span>固定间隔</span><span>{durationLabel(status.intervalMs)}</span></div>
        <div className="automation-meta-row"><span>下次执行</span><span>{dateLabel(status.paused ? 0n : status.nextAt)}</span></div>
        <div className="automation-meta-row"><span>状态</span><span role="status">{status.running ? '执行中' : status.paused ? '已暂停' : status.nextAt ? '等待执行' : '未安排'}</span></div>
      </div>}
      {status?.memory && <section className="automation-inbox" aria-labelledby="tick-memory-heading">
        <header className="automation-message-heading"><h2 id="tick-memory-heading">整理记忆</h2></header>
        <p className="tick-memory">{status.memory}</p>
      </section>}
      <section className="automation-inbox" aria-labelledby="tick-follows-heading">
        <header className="automation-message-heading">
          <h2 id="tick-follows-heading">关注</h2>
          <button className="chip" type="button" ref={add} onClick={() => setDraft({})}>添加关注</button>
        </header>
        <PanelStatus busy={follows.busy} error={follows.error} refresh={() => void refreshFollows()} />
        {follows.data && <ul className="tick-list">
          {follows.data.subscriptions.map(item => <li key={item.id} className="tick-row tick-follow">
            <div><span>{item.target}</span>{item.lastCheckedAt > 0n && <small>上次查验 {dateLabel(item.lastCheckedAt)}</small>}</div>
            <RowActions label={'关注选项 ' + item.target} items={[
              {id: 'edit', label: '编辑', action: () => setDraft(item)},
              {id: 'delete', label: '取消关注', danger: true, action: () => setRemoval(item)},
            ]} />
          </li>)}
        </ul>}
      </section>
      <section className="automation-inbox" aria-labelledby="tick-runs-heading">
        <header className="automation-message-heading"><h2 id="tick-runs-heading">运行记录</h2></header>
        <PanelStatus busy={runs.busy} error={runs.error} refresh={() => void refreshRuns()} />
        {!runs.busy && status && <>
          {status.runs.length ? <ul className="tick-list">{status.runs.map(run => <TickRun key={run.id} run={run} />)}</ul> :
            <p className="subtle">暂无运行记录</p>}
          <Pager previous={pagination.previous} next={status.nextBefore ? () => pagination.next(status.nextBefore) : undefined} />
        </>}
      </section>
    </div>
    {draft && <EditDialog title={draft.id ? '编辑关注' : '添加关注'} close={() => setDraft(undefined)} save={async form => {
      await api.putTickSubscription({id: draft.id, target: field(form, 'target')})
      await refresh()
    }}>
      <label>主题或网址<input name="target" defaultValue={draft.target} required autoFocus /></label>
    </EditDialog>}
    {removal && <ConfirmAction action={{ title: '取消关注', description: `取消关注「${removal.target}」？`, label: '取消关注', danger: true,
      run: async () => {
        await api.deleteTickSubscription({id: removal.id})
        await refresh()
        requestAnimationFrame(() => add.current?.focus())
      },
    }} close={() => setRemoval(undefined)} />}
  </section>
}
