import { type ReactNode } from 'react'
import { Mic, ScanText, Volume2, Wrench } from 'lucide-react'
import { teamControl } from '../../tasks/team-activity'
import { isQuestionEvent, readQuestionResolution } from '../plan/question-events'
import { BookOpenIcon, GlobeIcon, SearchIcon, TerminalIcon } from '../../../../shared/ui/openai-icons'
import { type Event } from '../../../../rpc/cloud/v1/conversations_pb'

export const toolCategories = {
  read: {icon: BookOpenIcon, label: '读取了文件', item: '已读取'},
  search: {icon: SearchIcon, label: '搜索了内容', item: '已搜索'},
  web: {icon: GlobeIcon, label: '搜索了网页', item: '已访问网页'},
  document: {icon: ScanText, label: '识别了文档', item: '已识别'},
  pdf: {icon: BookOpenIcon, label: '使用了内置 PDF 备用工具', item: '已读取 PDF'},
  asr: {icon: Mic, label: '识别了语音', item: '已识别语音'},
  speech: {icon: Volume2, label: '合成了语音', item: '已合成语音'},
  shell: {icon: TerminalIcon, label: '运行了命令', item: '已运行'},
  tool: {icon: Wrench, label: '调用了工具', item: '已调用'},
} as const

type Category = keyof typeof toolCategories
export function toolCategory(event: Event): Category {
  const name = event.tool?.category
  return name && Object.hasOwn(toolCategories, name) ? name as Category : 'tool'
}

export type ReasoningItem = {kind: 'reasoning'; step: bigint; text: string; streaming: boolean; revision?: number}
export const stepLabels = {pending: '待处理', in_progress: '进行中', completed: '已完成'}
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

type ProcessItem =
  | {kind: 'team'; events: Event[]}
  | {kind: 'tools'; events: Event[]}
  | {kind: 'plan'; event: Event; steps: PlanStep[]}
  | {kind: 'question'; event: Event; resolution?: ReturnType<typeof readQuestionResolution>}
  | {kind: 'activity'; event: Event}
  | ReasoningItem

export function processItems(events: Event[], active: boolean, finalText?: string, steeringMessages?: ReadonlyMap<string, ReactNode>) {
  const ordered: Event[] = []
  const results = new Map<bigint, Event>()
  const pendingTools = new Map<bigint, NonNullable<Event['tool']>>()
  const reasoningSteps = new Map<bigint, bigint>()
  let preview: ReasoningItem | undefined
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
        if (!steeringMessages?.has(event.text)) break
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
  const repeatedFinal = finalText ? ordered.findLast(event => (event.kind === 'step.text' || event.kind === 'progress') && event.text === finalText) : undefined
  const hasTeam = ordered.some(event=>event.kind==='team')
  let team: Extract<ProcessItem,{kind:'team'}> | undefined
  let latestPlan: bigint | undefined
  for (const event of ordered) {
    if (hasTeam && (event.kind==='task' || teamControl(event.tool?.name) && results.get(event.sequence)?.tool?.status!=='failed')) continue
    if (event.kind==='team' || event.kind==='runtime') {
      if (!team) {
        team={kind:'team',events:[]}
        items.push(team)
      }
      team.events.push(event)
      continue
    }
    if (event.kind==='resume') team=undefined
    if (event === repeatedFinal) continue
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
      items.push({kind: 'reasoning', step: reasoningSteps.get(event.sequence) ?? event.sequence, text: event.text, streaming: false})
    } else {
      items.push({kind: 'activity', event})
    }
  }
  const streamingReasoning = !!preview?.streaming && !liveText
  if (preview) items.push({...preview, streaming: streamingReasoning})
  return {items, results, liveText, streamingReasoning, pendingTools, modelStep, latestPlan}
}
