import { useEffect, useId, useLayoutEffect, useRef, useState, type CSSProperties } from 'react'
import { api } from '../../../shared/api/api'
import type { ModelChoice } from './models/reasoning'
import type { ConversationContextUsage, GetConversationContextResponse } from '../../../rpc/cloud/v1/conversations_pb'
import './composer-context-usage.css'

const count = new Intl.NumberFormat('zh-CN')
const percent = new Intl.NumberFormat('zh-CN', { style: 'percent', maximumFractionDigits: 1 })
const label = '上下文用量'
const tokens = (value?: bigint) => value === undefined ? '—' : count.format(value)

type Summary = { key: string; data: GetConversationContextResponse }

export function ComposerContextUsage({ conversation, choice, homeLimit, revision, onPin }: {
  conversation?: string; choice: ModelChoice; homeLimit?: bigint; revision?: string; onPin: () => void
}) {
  const {alias, effort, runtimeMode} = choice
  const key = JSON.stringify([conversation, alias])
  const [summary, setSummary] = useState<Summary>()
  const [failedKey, setFailedKey] = useState<string>()
  const [retry, setRetry] = useState(0)
  const current = summary?.key === key ? summary.data : undefined
  const used = current?.runtime?.estimatedInputTokens
  const limitValue = conversation ? current?.runtime?.contextLimit : homeLimit
  const limit = limitValue && limitValue > 0n ? limitValue : undefined
  const ratio = used !== undefined && limit ? Number(used) / Number(limit) : undefined
  const fill = ratio === undefined ? 0 : Math.min(100, ratio * 100)
  const remaining = used !== undefined && limit ? (limit > used ? limit - used : 0n) : undefined
  const failure = failedKey === key

  useEffect(() => {
    if (!conversation || revision === undefined) return
    const request = new AbortController()
    setFailedKey(undefined)
    void api.getConversationContext({id: conversation, modelSelection: {alias, effort, runtimeMode}, summaryOnly: true}, {signal: request.signal})
      .then(data => { if (!request.signal.aborted) setSummary({key, data}) })
      .catch(() => { if (!request.signal.aborted) setFailedKey(key) })
    return () => request.abort()
  }, [conversation, alias, effort, runtimeMode, key, revision, retry])

  const id = useId()
  const trigger = useRef<HTMLButtonElement>(null)
  const panel = useRef<HTMLDivElement>(null)
  const timer = useRef<number>(undefined)
  const [open, setOpen] = useState<'preview' | 'pinned'>()
  const expanded = !!open

  function dismiss() {
    window.clearTimeout(timer.current)
    setOpen(undefined)
  }

  useLayoutEffect(() => () => window.clearTimeout(timer.current), [])
  useLayoutEffect(() => {
    const button = trigger.current
    const popup = panel.current
    if (!expanded || !button || !popup) return
    popup.showPopover()

    function position() {
      const rect = button!.getBoundingClientRect()
      const viewport = window.visualViewport
      const left = (viewport?.offsetLeft ?? 0) + 8
      const top = (viewport?.offsetTop ?? 0) + 8
      const right = left + (viewport?.width ?? innerWidth) - 16
      const bottom = top + (viewport?.height ?? innerHeight) - 16
      if (rect.bottom <= top || rect.top >= bottom || rect.right <= left || rect.left >= right) {
        dismiss()
        return
      }

      const width = Math.min(320, right - left)
      popup!.style.width = `${width}px`
      const above = rect.top - top - 6
      const below = bottom - rect.bottom - 6
      const showAbove = above >= popup!.scrollHeight + 2 || above >= below
      const height = Math.max(0, showAbove ? above : below)
      const x = rect.left + (rect.width - width) / 2
      popup!.style.maxHeight = `${height}px`
      popup!.style.left = `${Math.max(left, Math.min(x, right - width))}px`
      popup!.style.top = `${showAbove ? rect.top - popup!.offsetHeight - 6 : rect.bottom + 6}px`
      popup!.dataset.above = String(showAbove)
    }

    function outside(event: PointerEvent) {
      const target = event.target as Node
      if (!button!.contains(target) && !popup!.contains(target)) dismiss()
    }

    function escape(event: KeyboardEvent) {
      if (event.key !== 'Escape' || event.isComposing) return
      event.preventDefault()
      event.stopPropagation()
      if (popup!.contains(document.activeElement)) button!.focus({preventScroll: true})
      dismiss()
    }

    const resize = new ResizeObserver(position)
    resize.observe(button)
    resize.observe(popup)
    position()
    window.addEventListener('keydown', escape, true)
    window.addEventListener('scroll', position, true)
    window.addEventListener('resize', position)
    window.visualViewport?.addEventListener('resize', position)
    window.visualViewport?.addEventListener('scroll', position)
    document.addEventListener('pointerdown', outside, true)
    return () => {
      resize.disconnect()
      popup.hidePopover()
      window.removeEventListener('keydown', escape, true)
      window.removeEventListener('scroll', position, true)
      window.removeEventListener('resize', position)
      window.visualViewport?.removeEventListener('resize', position)
      window.visualViewport?.removeEventListener('scroll', position)
      document.removeEventListener('pointerdown', outside, true)
    }
  }, [expanded])

  return <div className="composer-context" style={{'--context-fill': `${fill}%`} as CSSProperties}
    onPointerLeave={event => {
      if (event.pointerType === 'touch' || open === 'pinned') return
      window.clearTimeout(timer.current)
      if (!trigger.current?.matches(':focus-visible')) timer.current = window.setTimeout(dismiss, 100)
    }}
    onBlur={event => {
      if (open === 'preview' && !event.currentTarget.contains(event.relatedTarget)) dismiss()
    }}>
    <button ref={trigger} type="button" className="icon composer-context-trigger" aria-label={label}
      aria-description={ratio === undefined ? undefined : `已用 ${percent.format(ratio)}`}
      aria-expanded={expanded} aria-controls={id}
      onPointerEnter={event => {
        if (event.pointerType === 'touch' || open === 'pinned') return
        window.clearTimeout(timer.current)
        if (!expanded) timer.current = window.setTimeout(() => setOpen('preview'), 340)
      }}
      onFocus={event => {
        if (!event.currentTarget.matches(':focus-visible')) return
        window.clearTimeout(timer.current)
        setOpen(value => value ?? 'preview')
      }}
      onClick={() => {
        window.clearTimeout(timer.current)
        if (open === 'pinned') dismiss()
        else {
          onPin()
          setOpen('pinned')
        }
      }}><span className="composer-context-ring" aria-hidden="true" /></button>
    <div ref={panel} id={id} role="region" aria-label={label} className="composer-context-popover" popover="manual"
      onPointerEnter={() => window.clearTimeout(timer.current)}>
      <div className="composer-context-heading"><strong>{label}</strong><span>{used === undefined ? '—' : `约 ${tokens(used)}`} / {tokens(limit)}</span></div>
      {ratio !== undefined && <>
        <div className="composer-context-bar" role="progressbar" aria-label={label} aria-valuenow={Math.round(fill)}
          aria-valuetext={percent.format(ratio)} />
        <div className="composer-context-caption"><span>已用 {percent.format(ratio)}</span><span>剩余 {tokens(remaining)}</span></div>
      </>}
      {conversation && !current && !failure && <p className="composer-context-status" role="status">正在读取…</p>}
      {failure && <p className="composer-context-status" role="status">读取失败 <button type="button" onClick={() => {
        trigger.current?.focus({preventScroll: true})
        setRetry(value => value + 1)
      }}>重试</button></p>}
      {current?.recentUsage && <RecentUsage usage={current.recentUsage} />}
    </div>
  </div>
}

function RecentUsage({usage}: {usage: ConversationContextUsage}) {
  if (!usage.reportedCalls) return null
  return <section className="composer-context-recent" aria-label="最近一轮用量">
    <div className="composer-context-caption">
      <h3>最近一轮用量</h3>
      {usage.reportedCalls < usage.calls && <span>已上报 {tokens(usage.reportedCalls)} / {tokens(usage.calls)} 次</span>}
    </div>
    <dl>
      <dt>输入</dt><dd>{tokens(usage.inputTokens)} token</dd>
      <dt>输出</dt><dd>{tokens(usage.outputTokens)} token</dd>
      {usage.cacheReportedCalls === usage.calls && <><dt>缓存读取</dt><dd>{tokens(usage.cacheReadTokens)} token</dd></>}
    </dl>
  </section>
}
