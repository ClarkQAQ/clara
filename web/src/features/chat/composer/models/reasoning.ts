import type { ListModelsResponse, ModelOption } from '../../../../rpc/cloud/v1/models_pb'
import type { ComposerSettings } from '../../../../rpc/cloud/v1/preferences_pb'

const effortLabels=new Map([
  ['none','关'],['minimal','最低'],['low','低'],['medium','中'],['high','高'],['xhigh','更高'],['max','极高'],
])
export const effortOrder=[...effortLabels.keys()]
export type RuntimeMode = '' | 'ultra' | 'persistent'
export const runtimeMode = (value: unknown): RuntimeMode => value === 'ultra' || value === 'persistent' ? value : ''
export type ModelChoice={alias:string;effort:string;runtimeMode?:RuntimeMode}
export const defaultChoice:ModelChoice={alias:'',effort:''}

export type RuntimeModes = Record<Exclude<RuntimeMode, ''>, boolean>

export function runtimeModes(settings: Pick<ComposerSettings, 'showUltraMode' | 'showPersistentMode'>, personal = false): RuntimeModes {
  return {
    ultra: !personal && settings.showUltraMode !== false,
    persistent: !personal && settings.showPersistentMode !== false,
  }
}

export function defaultEffortLabel(level:string) {
  return effortLabels.get(level) ?? level
}

export function modelReasoningLevels(model?:ModelOption) {
  const levels=model?.reasoningLevels.length ? model.reasoningLevels : model?.reasoningEfforts.map(level=>({level,displayName:''})) ?? []
  return levels.map(({level,displayName})=>({level,label:displayName || defaultEffortLabel(level)}))
}

export function pickerLevels(model: ModelOption | undefined, modes: RuntimeModes) {
  const levels = modelReasoningLevels(model)
  if (!levels.length && (modes.ultra || modes.persistent)) levels.push({level: '', label: '默认强度'})
  if (modes.ultra) levels.push({level: 'ultra', label: 'Ultra'})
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
