import type { BillingRights } from '../../rpc/cloud/v1/billing_pb'

export const toolKinds = [
  {id: 'search', label: '网页搜索'},
  {id: 'speech', label: '语音合成'},
  {id: 'asr', label: '语音识别'},
  {id: 'document', label: '文档识别'},
] as const

export type ToolKind = typeof toolKinds[number]['id']

export function toolLabels(rights?: BillingRights) {
  const labels: string[] = toolKinds.filter(({id}) => rights?.[id]?.enabled).map(({label}) => label)
  if (rights?.allMcpServices) labels.push('全部 MCP 服务')
  else if (rights?.mcpChannelIds.length) labels.push('MCP · ' + rights.mcpChannelIds.length + ' 项服务')
  else if (rights) labels.push(...rights.mcpServiceNames.map(name => 'MCP · ' + name))
  return labels.join('、')
}

const providers = {deepseek: 'DeepSeek', openserp: 'OpenSERP', breeze: 'Breeze', audiocpp: 'audio.cpp'}

export function toolProviderLabel(provider: string) {
  return providers[provider as keyof typeof providers] ?? provider
}
