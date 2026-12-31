import { createContext, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { locale, t } from '../../../../../web/src/shared/i18n'
import { usePreferences } from '../../../../../web/src/shared/preferences/preferences-context'
import { ChevronRightIcon } from '../../../../../web/src/shared/ui/openai-icons'
import { type Event } from '../../../../../web/src/rpc/cloud/v1/conversations_pb'
import { FoldContent } from '../fold-content'
import { useElapsedTime } from '../scroll/timeline-controls'
import { toolCategory, type ProcessItem } from './process-items'

export const FollowedCall = createContext<bigint | undefined>(undefined)

export function failedCall(event?: Event) {
  return event?.tool?.status === 'failed' || event?.tool?.status === 'interrupted'
}

function StepLabel({step, children}: {step: string; children: ReactNode}) {
  const {reducedMotion} = usePreferences()
  const latest = useRef({step, children})
  const [previous, setPrevious] = useState<ReactNode>()
  useLayoutEffect(() => {
    if (reducedMotion) setPrevious(undefined)
    else if (latest.current.step !== step) setPrevious(latest.current.children)
    latest.current = {step, children}
  }, [step, children, reducedMotion])
  return <span className="step-label">
    <span key={step} onAnimationEnd={() => setPrevious(undefined)}>
      {previous && <span aria-hidden="true">{previous}</span>}
      <span>{children}</span>
    </span>
  </span>
}

export function ExecutionSection({items, results, pendingTools, live, children}: {
  items: ProcessItem[]
  results: Map<bigint, Event>
  pendingTools: ReadonlyMap<bigint, unknown>
  live: boolean
  children: ReactNode
}) {
  const {appearance} = usePreferences()
  const [override, setOverride] = useState<boolean>()
  let started = 0n
  let finished = 0n
  let thoughts = 0
  let scripts = 0
  let commands = 0
  let others = 0
  let failures = 0
  let current: Event | undefined
  function include(start: bigint, end: bigint) {
    if (start && (!started || start < started)) started = start
    if (end > finished) finished = end
  }
  for (const item of items) {
    if (item.kind === 'reasoning') {
      thoughts++
      include(item.startedAt, item.finishedAt)
    }
    if (item.kind !== 'tools') continue
    for (const event of item.events) {
      const category = toolCategory(event)
      const result = results.get(event.sequence)
      include(event.createdAt, result?.createdAt || event.createdAt)
      if (category === 'script') scripts++
      else if (category === 'shell') commands++
      else others++
      if (failedCall(result ?? event)) failures++
      if (pendingTools.has(event.sequence)) current = event
    }
  }
  const count = thoughts + scripts + commands + others
  const running = live || !!current
  const open = override ?? (running && appearance.expandExecution === true)
  const elapsed = useElapsedTime(started, running ? 0n : finished, running)
  const labels = [
    scripts && t('chat.tool.scripts', {count: scripts}),
    commands && t('chat.tool.commands', {count: commands}),
    others && t('chat.tool.others', {count: others}),
  ].filter(Boolean)
  const summary = labels.join(locale() === 'en' ? ', ' : '、') || t('chat.tool.thought')
  const action = !current ? t('chat.face.thinking') : toolCategory(current) === 'script' ? t('chat.tool.runningScript')
    : <>{t('chat.tool.running')} <span className={toolCategory(current) === 'shell' ? 'step-command' : ''}>{current.tool?.label || current.tool?.name}</span></>
  if (!count) return <div className="turn-process">{children}</div>
  return <div className="execution-section">
    <button className="step-summary" type="button" aria-expanded={open} onClick={() => setOverride(!open)}>
      {running && <i className="plan-dots" data-live aria-hidden><i /><i /><i /><i /></i>}
      <StepLabel step={running ? String(current?.sequence ?? 'thinking') : 'done'}>
        {running && !open ? action : <>{running ? t('chat.timeline.execution') : summary} · {t('chat.tool.steps', {count})}</>}
      </StepLabel>
      {failures > 0 && <small className="step-failure">{t('chat.tool.failures', {count: failures})}</small>}
      <small>{elapsed}</small><ChevronRightIcon className="disclosure-chevron" />
    </button>
    <FoldContent open={open}>
      <FollowedCall value={current?.sequence}><div className="turn-process">{children}</div></FollowedCall>
    </FoldContent>
  </div>
}
