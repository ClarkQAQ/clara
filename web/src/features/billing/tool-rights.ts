import type { BillingRights } from '../../rpc/cloud/v1/billing_pb'

export const toolKinds = [
  {id: 'search', label: '网页搜索'},
  {id: 'speech', label: '语音合成'},
  {id: 'asr', label: '语音识别'},
  {id: 'document', label: '文档识别'},
] as const

export type ToolKind = typeof toolKinds[number]['id']

export function toolLabels(rights?: BillingRights) {
  return toolKinds.filter(({id}) => rights?.[id]?.enabled).map(({label}) => label).join('、')
}

const providers = {deepseek: 'DeepSeek', openserp: 'OpenSERP', breeze: 'Breeze', audiocpp: 'audio.cpp'}

export function toolProviderLabel(provider: string) {
  return providers[provider as keyof typeof providers] ?? provider
}
