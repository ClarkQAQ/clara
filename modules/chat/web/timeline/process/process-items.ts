import { moduleActivity } from './tool-format'
import { type ReactNode } from 'react'
import { Code, Mic, ScanText, Volume2, Wrench } from 'lucide-react'
import { teamControl } from '../../tasks/team-activity'
import { isQuestionEvent, readQuestionResolution } from '../plan/question-events'
import { BookOpenIcon, GlobeIcon, SearchIcon, TerminalIcon } from '../../../../../web/src/shared/ui/openai-icons'
import { type Event } from '../../../../../web/src/rpc/cloud/v1/conversations_pb'

export const toolCategories = {
  read: {icon: BookOpenIcon, label: 'chat.tool.read', item: 'chat.tool.readItem'},
  search: {icon: SearchIcon, label: 'chat.tool.search', item: 'chat.tool.searchItem'},
  web: {icon: GlobeIcon, label: 'chat.tool.web', item: 'chat.tool.webItem'},
  document: {icon: ScanText, label: 'chat.tool.document', item: 'chat.tool.documentItem'},
  pdf: {icon: BookOpenIcon, label: 'chat.tool.pdf', item: 'chat.tool.pdfItem'},
  asr: {icon: Mic, label: 'chat.tool.asr', item: 'chat.tool.asrItem'},
  speech: {icon: Volume2, label: 'chat.tool.speech', item: 'chat.tool.speechItem'},
  script: {icon: Code, label: 'chat.tool.script', item: 'chat.tool.script'},
  shell: {icon: TerminalIcon, label: 'chat.tool.shell', item: 'chat.tool.shellItem'},
  mcp: {icon: Wrench, label: 'chat.tool.mcp', item: 'chat.tool.called'},
  tool: {icon: Wrench, label: 'chat.tool.generic', item: 'chat.tool.called'},
} as const

type Category = keyof typeof toolCategories
export function toolCategory(event: Event): Category {
  const category = event.tool && moduleActivity(event.tool.name)?.category
  if (category) return category
  if (event.tool?.name === 'codemode') return 'script'
  const name = event.tool?.category
  return name && Object.hasOwn(toolCategories, name) ? name as Category : 'tool'
}

export type ReasoningItem = {kind: 'reasoning'; step: bigint; startedAt: bigint; finishedAt: bigint; text: string; streaming: boolean; revision?: number}
export const stepLabels = {pending: 'chat.step.pending', in_progress: 'chat.step.active', completed: 'common.state.completed'} as const
export type PlanStep = {step: string; status: keyof typeof stepLabels}
const byteLengths = new WeakMap<Event, bigint>()
const planSnapshots = new WeakMap<Event, PlanStep[]>()
function readPlanSteps(event: Event): PlanStep[] | undefined {
  const cached = planSnapshots.get(event)
  if (cached) return cached
  try {
    const steps = JSON.parse(event.text)?.plan
    if (!Array.isArray(steps) || !steps.length || !steps.every(item =>
      typeof item?.step === 'string' && item.step.trim() && typeof item.status === 'string' && Object.hasOwn(stepLabels, item.status))) return
    planSnapshots.set(event, steps)
    return steps
  } catch { /* Older plan events may have no usable snapshot. */ }
}

export type ProcessItem =
  | {kind: 'team'; events: Event[]}
  | {kind: 'tools'; events: Event[]}
  | {kind: 'plan'; event: Event; steps: PlanStep[]}
  | {kind: 'question'; event: Event; resolution?: ReturnType<typeof readQuestionResolution>}
  | {kind: 'activity'; event: Event}
  | ReasoningItem

function isProgress(event: Event) {
  return event.kind === 'progress' || event.kind === 'step.text'
}

type ProcessSection = {key: string; message?: Event; lead?: ProcessItem; details: ProcessItem[]}

function processSections(items: ProcessItem[], beforePage: bigint) {
  let section: ProcessSection = {key: 'start', details: []}
  const sections = [section]
  for (const item of items) {
    if (item.kind === 'question' || item.kind === 'plan' || item.kind === 'team') {
      const event = item.kind === 'team' ? item.events[0] : item.event
      section = {key: String(event.sequence), lead: item, details: []}
      sections.push(section)
      continue
    }
    if (item.kind === 'activity') {
      const {event} = item
      if (event.kind === 'steer' || event.kind === 'task.message' ||
          (event.sequence > beforePage && isProgress(event) && event.text.trim())) {
        section = {key: String(event.sequence), message: event, details: []}
        sections.push(section)
        continue
      }
    }
    section.details.push(item)
  }
  return sections
}

export function processItems(events: Event[], active: boolean, finalText?: string, steeringMessages?: ReadonlyMap<string, ReactNode>, userStopped = false) {
  const ordered: Event[] = []
  const results = new Map<bigint, Event>()
  const nested = new Map<bigint, Event[]>()
  const scripts = new Map<string, Event>()
  const streams = new Map<bigint, {text: string; offset: bigint; next: bigint}>()
  const starts = new Map<bigint, bigint>()
  const pendingTools = new Map<bigint, NonNullable<Event['tool']>>()
  const reasoningSteps = new Map<bigint, bigint>()
  let preview: ReasoningItem | undefined
  let beforePage = 0n
  let hasSteer = false
  let stepStart = 0
  let modelStep = 0n
  let liveText = ''
  for (const event of events) {
    switch (event.kind) {
      case 'text.delta':
        liveText += event.text
        break
      case 'model.start':
        modelStep = event.sequence
        starts.set(modelStep, event.createdAt)
        preview = undefined
        stepStart = ordered.length
        liveText = ''
        pendingTools.clear()
        break
      case 'model.end':
        preview = undefined
        break
      case 'step':
        if (event.text !== 'final') liveText = ''
        pendingTools.clear()
        stepStart = ordered.length
        break
      case 'step.text':
        // Older turns recorded progress at the end of the step.
        while (ordered[stepStart]?.kind === 'reasoning.text' || ordered[stepStart]?.kind === 'reasoning.summary') stepStart++
        ordered.splice(stepStart, 0, event)
        liveText = ''
        break
      case 'steer':
        if (!steeringMessages?.has(event.text)) {
          // A message page can start partway through a turn whose events are already loaded.
          if (!hasSteer) beforePage = event.sequence
          break
        }
        hasSteer = true
        // Keep leading inputs ahead of late step.text without moving progress past tools.
        if (ordered.length === stepStart) stepStart++
        ordered.push(event)
        break
      case 'progress':
      case 'resume':
        preview = undefined
        liveText = ''
        if (event.kind === 'resume') pendingTools.clear()
        ordered.push(event)
        break
      case 'tool.call': {
        const tool = event.tool
        if (active && tool?.status === 'running') pendingTools.set(event.sequence, tool)
        if (tool?.scriptId) {
          const root = scripts.get(tool.scriptId)
          if (tool.parentCallId && root) {
            const calls = nested.get(root.sequence) ?? []
            const index = calls.findIndex(call => call.tool?.callId === tool.callId)
            if (index === -1) calls.push(event)
            else calls[index] = event
            nested.set(root.sequence, calls)
            break
          }
          if (tool.name === 'codemode') {
            scripts.set(tool.scriptId, event)
            if (root) {
              // Retain the original position but read status, output and timing
              // from the new invocation. Completed children keep their receipts.
              ordered[ordered.indexOf(root)] = event
              nested.set(event.sequence, nested.get(root.sequence) ?? [])
              nested.delete(root.sequence)
              break
            }
          }
        }
        ordered.push(event)
        break
      }
      case 'tool.output': {
        if (!event.tool) break
        const {callSequence, offset, delta} = event.tool
        const previous = streams.get(callSequence)
        if (previous && offset < previous.next) break
        // Keep only a contiguous suffix. The details request supplies any missing prefix.
        const stream = previous?.next === offset ? previous : {text: '', offset, next: offset}
        stream.text += delta
        const size = byteLengths.get(event) ?? BigInt(new TextEncoder().encode(delta).length)
        byteLengths.set(event, size)
        stream.next = offset + size
        streams.set(callSequence, stream)
        break
      }
      case 'tool.result':
        if (event.tool) {
          const id = event.tool.callSequence
          results.set(id, event)
          pendingTools.delete(id)
        }
        break
      case 'reasoning.preview':
        if (active) {
          try {
            const value = JSON.parse(event.text)
            if (typeof value?.text === 'string' && value.text) {
              preview = {kind: 'reasoning', step: modelStep || event.sequence, startedAt: starts.get(modelStep) || event.createdAt, finishedAt: 0n, text: value.text, streaming: value.active === true, revision: Number.isSafeInteger(value.revision) ? value.revision : 0}
            }
          } catch { /* Ignore incomplete previews. */ }
        }
        break
      case 'reasoning.text':
      case 'reasoning.summary':
        preview = undefined
        reasoningSteps.set(event.sequence, modelStep || event.sequence)
        ordered.push(event)
        break
      case 'tool':
      case 'question':
      case 'question.async':
      case 'question.answered':
      case 'question.canceled':
      case 'team':
      case 'task.message':
      case 'runtime':
      case 'task':
      case 'plan':
        ordered.push(event)
        break
    }
  }
  const items: ProcessItem[] = []
  const questions = new Map<bigint, Extract<ProcessItem, {kind: 'question'}>>()
  let legacyQuestion: Extract<ProcessItem, {kind: 'question'}> | undefined
  const lastSteer = ordered.findLastIndex(event => event.kind === 'steer')
  // Stopping can save an earlier progress message as the reply. Keep it in its original position.
  const repeatedFinal = finalText ? ordered.findLast((event, i) =>
    (userStopped || i > lastSteer) && isProgress(event) && event.text === finalText) : undefined
  const hasTeam = ordered.some(event=>event.kind==='team')
  let team: Extract<ProcessItem,{kind:'team'}> | undefined
  let latestPlan: Extract<ProcessItem, {kind: 'plan'}> | undefined
  for (const event of ordered) {
    if (hasTeam && (event.kind==='task' || teamControl(event.tool?.name) && results.get(event.sequence)?.tool?.status!=='failed')) continue
    if (event.kind === 'runtime') {
      items.push({kind: 'team', events: [event]})
      team = undefined
      continue
    }
    // A task can start before a follow-up and finish after it.
    if (event.kind === 'team') {
      if (!team) {
        team={kind:'team',events:[]}
        items.push(team)
      }
      team.events.push(event)
      continue
    }
    if (event.kind === 'resume') team = undefined
    if (!userStopped && event === repeatedFinal) continue
    if (isQuestionEvent(event)) {
      const item = {kind: 'question', event} as const
      questions.set(event.sequence, item)
      if (event.kind === 'question') legacyQuestion = item
      items.push(item)
      continue
    }
    const resolution = readQuestionResolution(event)
    if (resolution) {
      const item = resolution.sequence === undefined ? legacyQuestion : questions.get(resolution.sequence)
      if (item) item.resolution = resolution
      if (item === legacyQuestion) legacyQuestion = undefined
      continue
    }
    if (event.kind === 'tool' || event.kind === 'tool.call') {
      const last = items.at(-1)
      if (last?.kind === 'tools') last.events.push(event)
      else items.push({kind: 'tools', events: [event]})
    } else if (event.kind === 'plan') {
      const steps = readPlanSteps(event)
      if (steps) {
        const previous = latestPlan?.steps
        if (previous?.length === steps.length && steps.every(({step, status}, i) =>
          step === previous[i].step && status === previous[i].status)) continue
        latestPlan = {kind: 'plan', event, steps}
        items.push(latestPlan)
      } else items.push({kind: 'activity', event})
    } else if (event.kind === 'reasoning.summary' || event.kind === 'reasoning.text') {
      const step = reasoningSteps.get(event.sequence) ?? event.sequence
      const last = items.at(-1)
      if (last?.kind === 'reasoning' && last.step === step) {
        last.text += event.text
        last.finishedAt = event.createdAt
      } else items.push({kind: 'reasoning', step, startedAt: starts.get(step) || event.createdAt, finishedAt: event.createdAt, text: event.text, streaming: false})
    } else {
      items.push({kind: 'activity', event})
    }
  }
  const streamingReasoning = !!preview?.streaming && !liveText.trim()
  if (preview) items.push({...preview, streaming: streamingReasoning})
  return {
    sections: processSections(items, beforePage), inlineFinal: userStopped ? repeatedFinal : undefined,
    results, nested, streams, liveText, streamingReasoning, pendingTools, modelStep, latestPlan: latestPlan?.event.sequence,
  }
}
