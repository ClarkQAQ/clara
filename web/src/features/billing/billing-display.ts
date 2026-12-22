import { formatAccountTime } from '../../shared/lib/account-time'
import type { BillingOverview } from '../../rpc/cloud/v1/billing_pb'

const requestSources: Record<string, string> = {agent: 'Agent', api: 'API', tool: '工具', other: '其他'}

export const toolKindLabels: Record<string, string> = {
  web_search: '网页搜索', web_fetch: '网页抓取', speech: '语音合成', asr: '语音识别', document_ocr: '文档识别', mcp: 'MCP',
}
export const requestKindLabels = {model: '模型', ...toolKindLabels}

const toolUnits: Record<string, string> = {
  web_search: '次', web_fetch: '次', speech: '计费字符', asr: '秒', document_ocr: '页', mcp: '次',
}

export function requestToolLabel(item: {kind: string; alias: string}) {
  return item.kind === 'mcp' && item.alias ? 'MCP · ' + item.alias : toolKindLabels[item.kind]
}

export function toolQuantityLabel(kind: string, quantity?: bigint) {
  const unit = toolUnits[kind]
  return quantity === undefined || !unit ? '—' : `${quantity.toLocaleString()} ${unit}`
}

export function requestUsageLabel(item: {kind: string; quantity?: bigint; inputTokens?: bigint; outputTokens?: bigint}) {
  if (toolKindLabels[item.kind]) return toolQuantityLabel(item.kind, item.quantity)
  return `${item.inputTokens?.toLocaleString() ?? '—'} / ${item.outputTokens?.toLocaleString() ?? '—'}`
}

export function requestSourceLabel(source: string) {
  return requestSources[source] ?? requestSources.other
}

export const requestStateLabels: Record<string, string> = {
  running: '进行中',
  succeeded: '成功',
  failed: '失败',
  canceled: '已取消',
  interrupted: '已中断',
}

export function subscriptionEndLabel(endsAt: bigint, timezone: string) {
  return endsAt === 0n ? '永不过期' : formatAccountTime(endsAt, timezone)
}

export function effectivePlan(overview?: BillingOverview) {
  return overview?.subscription?.active ? overview.subscription : overview?.defaultPlan
}

export function planLabel(overview?: BillingOverview) {
  return effectivePlan(overview)?.name
}

export function nextBillingUpdate(overview: BillingOverview) {
  const sub = overview.subscription
  let next = sub?.active && sub.endsAt ? Number(sub.endsAt) : Infinity
  for (const window of effectivePlan(overview)?.windows ?? []) {
    if (window.resetsAt) next = Math.min(next, Number(window.resetsAt))
  }
  return next
}

const currencyTemplates = new Map([
  ['CNY', {prefix: '', suffix: ' 元'}],
  ['USD', {prefix: '$ ', suffix: ''}],
])

export function billingAmountLabel(amount: string | undefined, currency: string) {
  if (!amount) return '—'
  const {prefix, suffix} = currencyTemplates.get(currency) ?? {prefix: '', suffix: currency ? ' ' + currency : ''}
  const negative = amount.startsWith('-')
  const digits = negative ? amount.slice(1) : amount
  return `${negative ? '-' : ''}${prefix}${digits}${suffix}`
}

export function billingUnits(amount: string) {
  const [whole, fraction = ''] = amount.split('.')
  return BigInt(whole + fraction.padEnd(14, '0'))
}

export function topupSavings(price: string, amount: string) {
  const paid = billingUnits(price)
  const credited = billingUnits(amount)
  if (credited <= paid) return ''
  const percent = (credited - paid) * 100n / credited
  return percent > 0n ? '节省 ' + percent + '%' : ''
}

export function billingBalanceLabel(amount: string | undefined, currency: string) {
  const decimal = amount?.match(/^(-?)(\d+)(?:\.(\d+))?$/u)
  if (!decimal) return '—'

  const [, sign, whole, fraction = ''] = decimal
  const cents = BigInt(whole + fraction.slice(0, 2).padEnd(2, '0')) + (fraction.charAt(2) >= '5' ? 1n : 0n)
  const digits = cents.toString().padStart(3, '0')
  const decimals = digits.slice(-2).replace(/0+$/u, '')
  const magnitude = decimals ? `${digits.slice(0, -2)}.${decimals}` : digits.slice(0, -2)
  return billingAmountLabel(cents === 0n ? '0' : sign + magnitude, currency)
}
