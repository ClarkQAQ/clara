import { locale, t } from '../../../web/src/shared/i18n'
import { formatAccountTime } from '../../../web/src/shared/lib/account-time'
import type { BillingOverview } from '../../../web/src/rpc/cloud/v1/billing_pb'

const requestSources: Record<string, string> = {
  agent: 'Agent', api: 'API',
  get tool() { return t('billing.tool') },
  get other() { return t('billing.other') },
}

export const toolKindLabels: Record<string, string> = {
  get web_search() { return t('billing.tool.search') },
  get web_fetch() { return t('billing.tool.fetch') },
  get speech() { return t('billing.tool.speech') },
  get image() { return t('billing.tool.image') },
  get asr() { return t('billing.tool.asr') },
  get document_ocr() { return t('billing.tool.ocr') },
  mcp: 'MCP',
}
export const requestKindLabels = () => ({model: t('billing.model'), ...toolKindLabels})

const toolUnits: Record<string, 'billing.unit.calls' | 'billing.unit.characters' | 'billing.unit.seconds' | 'billing.unit.pages' | 'billing.unit.images'> = {
  web_search: 'billing.unit.calls', web_fetch: 'billing.unit.calls', speech: 'billing.unit.characters',
  image: 'billing.unit.images', asr: 'billing.unit.seconds', document_ocr: 'billing.unit.pages', mcp: 'billing.unit.calls',
}

export function requestToolLabel(item: {kind: string; alias: string}) {
  return item.kind === 'mcp' && item.alias ? 'MCP · ' + item.alias : toolKindLabels[item.kind]
}

export function toolQuantityLabel(kind: string, quantity?: bigint) {
  const unit = toolUnits[kind]
  return quantity === undefined || !unit ? '—' : t(unit, {count: quantity})
}

export function requestUsageLabel(item: {kind: string; quantity?: bigint; inputTokens?: bigint; outputTokens?: bigint}) {
  if (toolKindLabels[item.kind]) return toolQuantityLabel(item.kind, item.quantity)
  return `${item.inputTokens?.toLocaleString(locale()) ?? '—'} / ${item.outputTokens?.toLocaleString(locale()) ?? '—'}`
}

export function requestSourceLabel(source: string) {
  return requestSources[source] ?? requestSources.other
}

export const requestStateLabels: Record<string, string> = {
  get running() { return t('billing.status.running') },
  get succeeded() { return t('billing.status.success') },
  get failed() { return t('billing.status.failed') },
  get canceled() { return t('billing.status.canceled') },
  get interrupted() { return t('billing.status.interrupted') },
}

export function subscriptionEndLabel(endsAt: bigint, timezone: string) {
  return endsAt === 0n ? t('billing.neverExpires') : formatAccountTime(endsAt, timezone)
}

export function effectivePlan(overview?: BillingOverview) {
  return overview?.subscription?.active ? overview.subscription : overview?.defaultPlan
}

export function planLabel(overview?: BillingOverview) {
  return effectivePlan(overview)?.name
}

export function nextBillingUpdate(overview: BillingOverview) {
  const sub = overview.subscription
  const now = Date.now()
  let next = sub?.active && Number(sub.endsAt) > now ? Number(sub.endsAt) : Infinity
  for (const window of effectivePlan(overview)?.windows ?? []) {
    if (Number(window.resetsAt) > now) next = Math.min(next, Number(window.resetsAt))
  }
  return next
}

export function billingAmountLabel(amount: string | undefined, currency: string) {
  if (!amount) return '—'
  if (currency === 'CNY') return t('billing.cny', {amount})
  if (currency !== 'USD') return currency ? amount + ' ' + currency : amount
  const negative = amount.startsWith('-')
  const digits = negative ? amount.slice(1) : amount
  return `${negative ? '-' : ''}$ ${digits}`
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
  return percent > 0n ? t('billing.discount', {percent}) : ''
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
