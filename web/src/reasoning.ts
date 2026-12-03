import type { ListModelsResponse, ModelOption } from './rpc/cloud/v1/models_pb'

const effortLabels=new Map([
  ['none','关'],['minimal','最低'],['low','低'],['medium','中'],['high','高'],['xhigh','更高'],['max','极高'],
])
export const effortOrder=[...effortLabels.keys()]
export type ModelChoice={alias:string;effort:string}
export const defaultChoice:ModelChoice={alias:'',effort:''}

export function defaultEffortLabel(level:string) {
  return effortLabels.get(level) ?? level
}

export function modelReasoningLevels(model?:ModelOption) {
  const levels=model?.reasoningLevels.length ? model.reasoningLevels : model?.reasoningEfforts.map(level=>({level,displayName:''})) ?? []
  return levels.map(({level,displayName})=>({level,label:displayName || defaultEffortLabel(level)}))
}

export function resolveModelChoice(choice:ModelChoice,catalog?:ListModelsResponse):ModelChoice {
  if(!catalog)return choice
  const alias=catalog.models.some(model=>model.alias===choice.alias) ? choice.alias : ''
  const model=catalog.models.find(item=>item.alias===(alias||catalog.defaultAlias))
  const effort=alias===choice.alias && modelReasoningLevels(model).some(item=>item.level===choice.effort) ? choice.effort : ''
  return {alias,effort}
}
