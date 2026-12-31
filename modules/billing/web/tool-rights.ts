import { t } from '../../../web/src/shared/i18n'
import type { BillingRights } from '../../../web/src/rpc/cloud/v1/billing_pb'

export const toolKinds = [
  {id: 'search', get label() { return t('billing.tool.search') }},
  {id: 'speech', get label() { return t('billing.tool.speech') }},
  {id: 'asr', get label() { return t('billing.tool.asr') }},
  {id: 'image', get label() { return t('billing.tool.image') }},
  {id: 'document', get label() { return t('billing.tool.ocr') }},
] as const

export type ToolKind = typeof toolKinds[number]['id']

export function toolLabels(rights?: BillingRights) {
  const labels: string[] = toolKinds.filter(({id}) => rights?.[id]?.enabled).map(({label}) => label)
  if (rights?.allMcpServices) labels.push(t('billing.tool.allMcp'))
  else if (rights?.mcpChannelIds.length) labels.push(t('billing.tool.mcp', {count: rights.mcpChannelIds.length}))
  else if (rights) labels.push(...rights.mcpServiceNames.map(name => 'MCP · ' + name))
  return labels.join(t('shared.listSeparator'))
}

const providers = {deepseek: 'DeepSeek', openserp: 'OpenSERP', breeze: 'Breeze', audiocpp: 'audio.cpp', sdcpp: 'sd.cpp'}

export function toolProviderLabel(provider: string) {
  return providers[provider as keyof typeof providers] ?? provider
}
