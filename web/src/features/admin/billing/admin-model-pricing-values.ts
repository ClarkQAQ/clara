import { DisplayError } from '../../../shared/errors/errors'
import type { ModelPrice, WeeklyModelPriceRule, WeeklyModelPriceTimeRange } from '../../../rpc/cloud/v1/models_pb'

export const defaultPricingTimezone = 'Asia/Shanghai'

export type TokenPrices = Pick<ModelPrice, 'input' | 'cacheRead' | 'output'>
export type TimeRangeDraft = Pick<WeeklyModelPriceTimeRange, 'startTime' | 'endTime'> & { id: number }
export type RuleDraft = TokenPrices & Pick<WeeklyModelPriceRule, 'name' | 'weekdays' | 'allDay'> & {
  id: number
  timeRanges: TimeRangeDraft[]
}
export type PriceDraft = TokenPrices & {
  name: string
  enabled: boolean
  timezone: string
  rules: RuleDraft[]
  hadRules: boolean
}

let ruleSequence = 0
let rangeSequence = 0

export function createTimeRangeDraft(range?: Pick<TimeRangeDraft, 'startTime' | 'endTime'>): TimeRangeDraft {
  return { id: ++rangeSequence, startTime: range?.startTime ?? '', endTime: range?.endTime ?? '' }
}

export function createRuleDraft(rule?: WeeklyModelPriceRule): RuleDraft {
  return {
    id: ++ruleSequence,
    name: rule?.name ?? '',
    weekdays: rule?.weekdays ?? [],
    allDay: rule?.allDay ?? true,
    timeRanges: rule?.timeRanges.length ? rule.timeRanges.map(createTimeRangeDraft) : [createTimeRangeDraft(rule)],
    input: rule?.input ?? '',
    cacheRead: rule?.cacheRead ?? '',
    output: rule?.output ?? '',
  }
}

export function createModelPriceDraft(price?: ModelPrice): PriceDraft {
  const rules = price?.weeklySchedule?.rules.map((rule, index) => ({
    ...createRuleDraft(rule), name: rule.name || `时段 ${index + 1}`,
  })) ?? []
  return {
    enabled: !!price,
    name: price?.name || '默认价格',
    ...tokenPriceInput(price),
    timezone: price?.weeklySchedule?.timezone || defaultPricingTimezone,
    rules,
    hadRules: rules.length > 0,
  }
}

function tokenPriceInput(prices?: TokenPrices): TokenPrices {
  return {
    input: prices?.input.trim() ?? '',
    cacheRead: prices?.cacheRead.trim() ?? '',
    output: prices?.output.trim() ?? '',
  }
}

export function modelPriceInput(draft: PriceDraft) {
  if (!draft.enabled) return undefined
  const price = { ...tokenPriceInput(draft), name: draft.name.trim() }
  if (!price.name) throw new DisplayError('请填写默认价格名称')
  if (!draft.rules.length) return draft.hadRules ? { ...price, weeklySchedule: { rules: [] } } : price
  if (draft.rules.some(rule => !rule.weekdays.length)) throw new DisplayError('请为每个计价时段选择星期')
  if (draft.rules.some(rule => !rule.name.trim())) throw new DisplayError('请填写每个计价时段的名称')

  return {
    ...price,
    weeklySchedule: {
      timezone: draft.timezone.trim(),
      rules: draft.rules.map(rule => ({
        ...tokenPriceInput(rule),
        name: rule.name.trim(),
        weekdays: rule.weekdays.slice().sort((first, second) => first - second),
        allDay: rule.allDay,
        timeRanges: rule.allDay ? [] : rule.timeRanges.map(({ startTime, endTime }) => ({ startTime, endTime })),
      })),
    },
  }
}
