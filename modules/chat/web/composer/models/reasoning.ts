import { t } from '../../../../../web/src/shared/i18n'
import type { ListModelsResponse, ModelOption } from '../../../../../web/src/rpc/cloud/v1/models_pb'
import type { ComposerSettings } from '../../../../../web/src/rpc/cloud/v1/preferences_pb'

const effortLabels = {
  none: 'chat.effort.none',
  minimal: 'chat.effort.minimal',
  low: 'chat.effort.low',
  medium: 'chat.effort.medium',
  high: 'chat.effort.high',
  xhigh: 'chat.effort.xhigh',
  max: 'chat.effort.max',
} as const
export const effortOrder = Object.keys(effortLabels)
export type RuntimeMode = '' | 'swarm' | 'persistent'
export function runtimeMode(value: unknown): RuntimeMode {
  if (value === 'ultra') return 'swarm'
  return value === 'swarm' || value === 'persistent' ? value : ''
}

export function runtimeLabel(value: unknown) {
  switch (runtimeMode(value)) {
    case 'swarm': return t('chat.model.swarm')
    case 'persistent': return t('chat.model.persistent')
    default: return ''
  }
}

export type ModelChoice={alias:string;effort:string;runtimeMode?:RuntimeMode}
export const defaultChoice:ModelChoice={alias:'',effort:''}

export type RuntimeModes = Record<Exclude<RuntimeMode, ''>, boolean>

export function runtimeModes(settings: Pick<ComposerSettings, 'showSwarmMode' | 'showPersistentMode'>, personal = false): RuntimeModes {
  return {
    swarm: !personal && settings.showSwarmMode !== false,
    persistent: !personal && settings.showPersistentMode !== false,
  }
}

export function defaultEffortLabel(level:string) {
  return Object.hasOwn(effortLabels, level) ? t(effortLabels[level as keyof typeof effortLabels]) : level
}

export function modelReasoningLevels(model?:ModelOption) {
  const levels=model?.reasoningLevels.length ? model.reasoningLevels : model?.reasoningEfforts.map(level=>({level,displayName:''})) ?? []
  return levels.map(({level,displayName})=>({level,label:displayName || defaultEffortLabel(level)}))
}

export function pickerLevels(model: ModelOption | undefined, modes: RuntimeModes) {
  const levels = modelReasoningLevels(model)
  if (!levels.length && (modes.swarm || modes.persistent)) levels.push({level: '', label: t('chat.model.default')})
  if (modes.swarm) levels.push({level: 'swarm', label: t('chat.model.swarm')})
  if (modes.persistent) levels.push({level: 'persistent', label: t('chat.model.persistent')})
  return levels
}

export function applyRuntimeModes(choice: ModelChoice, modes: RuntimeModes): ModelChoice {
  return choice.runtimeMode && !modes[choice.runtimeMode] ? {...choice, runtimeMode: ''} : choice
}

export function resolveModelChoice(choice: ModelChoice, catalog?: ListModelsResponse): ModelChoice {
  if (!catalog) return choice
  const model = catalog.models.find(item => item.alias === (choice.alias || catalog.defaultAlias))
  if (!model) return {...choice, alias: catalog.models[0]?.alias ?? '', effort: ''}
  const effort = modelReasoningLevels(model).some(item => item.level === choice.effort) ? choice.effort : ''
  return {...choice, effort}
}
