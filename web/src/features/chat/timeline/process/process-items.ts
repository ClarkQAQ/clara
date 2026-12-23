import { type ReactNode } from 'react'
import { Mic, ScanText, Volume2, Wrench } from 'lucide-react'
import { teamControl } from '../../tasks/team-activity'
import { isQuestionEvent, readQuestionResolution } from '../plan/question-events'
import { BookOpenIcon, GlobeIcon, SearchIcon, TerminalIcon } from '../../../../shared/ui/openai-icons'
import { type Event } from '../../../../rpc/cloud/v1/conversations_pb'

export const toolCategories = {
  read: {icon: BookOpenIcon, label: 'chat.tool.read', item: 'chat.tool.readItem'},
  search: {icon: SearchIcon, label: 'chat.tool.search', item: 'chat.tool.searchItem'},
  web: {icon: GlobeIcon, label: 'chat.tool.web', item: 'chat.tool.webItem'},
  document: {icon: ScanText, label: 'chat.tool.document', item: 'chat.tool.documentItem'},
  pdf: {icon: BookOpenIcon, label: 'chat.tool.pdf', item: 'chat.tool.pdfItem'},
  asr: {icon: Mic, label: 'chat.tool.asr', item: 'chat.tool.asrItem'},
  speech: {icon: Volume2, label: 'chat.tool.speech', item: 'chat.tool.speechItem'},
  shell: {icon: TerminalIcon, label: 'chat.tool.shell', item: 'chat.tool.shellItem'},
  mcp: {icon: Wrench, label: 'chat.tool.mcp', item: 'chat.tool.called'},
  tool: {icon: Wrench, label: 'chat.tool.generic', item: 'chat.tool.called'},
} as const

type Category = keyof typeof toolCategories
export function toolCategory(event: Event): Category {
  const name = event.tool?.category
  return name && Object.hasOwn(toolCategories, name) ? name as Category : 'tool'
}

export type ReasoningItem = {kind: 'reasoning'; step: bigint; text: string; streaming: boolean; revision?: number}
export const stepLabels = {pending: 'chat.step.pending', in_progress: 'chat.step.active', completed: 'common.state.completed'} as const
export type PlanStep = {step: string; status: keyof typeof stepLabels}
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

type ProcessSection = {key: string; message?: Event; question?: Extract<ProcessItem, {kind: 'question'}>; details: ProcessItem[]}

function processSections(items: ProcessItem[], beforePage: bigint) {
  let section: ProcessSection = {key: 'start', details: []}
  const sections = [section]
  let awaitingProgress = true
  const lastSteer = items.findLastIndex(item => item.kind === 'activity' && item.event.kind === 'steer')
  for (const [index, item] of items.entries()) {
    if (item.kind === 'question' && item.event.kind === 'question') {
      section = {key: String(item.event.sequence), question: item, details: []}
      sections.push(section)
      continue
    }
    if (item.kind === 'activity') {
      const {event} = item
      const steer = event.kind === 'steer'
      if (steer || (awaitingProgress && event.sequence > beforePage && isProgress(event) && event.text.trim())) {
        // Anchor details to the preceding message so new input keeps open tools mounted.
        section = {key: String(event.sequence), details: []}
        sections.push(section)
        awaitingProgress = steer
        if (steer || index < lastSteer) {
          section.message = event
          continue
        }
      }
    }
    section.details.push(item)
  }
  return sections
}

export function processItems(events: Event[], active: boolean, finalText?: string, steeringMessages?: ReadonlyMap<string, ReactNode>, userStopped = false) {
  const ordered: Event[] = []
  const results = new Map<bigint, Event>()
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
      case 'tool.call':
        if (active && event.tool) pendingTools.set(event.sequence, event.tool)
        ordered.push(event)
        break
      case 'tool.result':
        if (event.tool) {
          results.set(event.tool.callSequence, event)
          pendingTools.delete(event.tool.callSequence)
        }
        break
      case 'reasoning.preview':
        if (active) {
          try {
            const value = JSON.parse(event.text)
            if (typeof value?.text === 'string' && value.text) {
              preview = {kind: 'reasoning', step: modelStep || event.sequence, text: value.text, streaming: value.active === true, revision: Number.isSafeInteger(value.revision) ? value.revision : 0}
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
  let latestPlan: bigint | undefined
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
        latestPlan = event.sequence
        items.push({kind: 'plan', event, steps})
      } else items.push({kind: 'activity', event})
    } else if (event.kind === 'reasoning.summary' || event.kind === 'reasoning.text') {
      const step = reasoningSteps.get(event.sequence) ?? event.sequence
      const last = items.at(-1)
      if (last?.kind === 'reasoning' && last.step === step) last.text += event.text
      else items.push({kind: 'reasoning', step, text: event.text, streaming: false})
    } else {
      items.push({kind: 'activity', event})
    }
  }
  const streamingReasoning = !!preview?.streaming && !liveText
  if (preview) items.push({...preview, streaming: streamingReasoning})
  return {
    sections: processSections(items, beforePage), inlineFinal: userStopped ? repeatedFinal : undefined,
    results, liveText, streamingReasoning, pendingTools, modelStep, latestPlan,
  }
}
