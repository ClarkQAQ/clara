import { useState } from 'react'
import { createRuleDraft, createTimeRangeDraft, defaultPricingTimezone, type PriceDraft, type RuleDraft, type TimeRangeDraft, type TokenPrices } from './admin-model-pricing-values'
import { DateTimePicker } from '../../../shared/ui/date/date-time-picker'
import { AsyncSelect } from '../../../shared/ui/dropdown'
import { ChipSelect, Switch } from '../../../shared/ui/form-controls'
import { PlusIcon, TrashIcon } from '../../../shared/ui/openai-icons'
import { SettingsGroup } from '../../../shared/ui/forms/settings-components'
import { TooltipButton } from '../../../shared/ui/tooltip'
import './admin-model-pricing.css'

const timezones = Intl.supportedValuesOf?.('timeZone') ?? []
const weekdays = ['周一', '周二', '周三', '周四', '周五', '周六', '周日']
  .map((label, index) => ({ value: String(index + 1), label }))
const priceFields = [
  { key: 'input', label: '输入', name: 'inputPrice', required: true },
  { key: 'cacheRead', label: '缓存读取（可选）', name: 'cachePrice', required: false },
  { key: 'output', label: '输出', name: 'outputPrice', required: true },
] as const

function timezoneOptionLabel(timezone: string, now: Date) {
  try {
    const offset = new Intl.DateTimeFormat('en-US', { timeZone: timezone, timeZoneName: 'longOffset' })
      .formatToParts(now).find(part => part.type === 'timeZoneName')?.value
    if (offset?.startsWith('GMT') || offset?.startsWith('UTC')) {
      const hoursAndMinutes = offset.slice(3).replace('-', '−') || '+00:00'
      return `${timezone} (UTC${hoursAndMinutes})`
    }
  } catch (error) {
    if (!(error instanceof RangeError)) throw error
  }
  return timezone
}

function timezoneSearchText(value: string) {
  return value.toLowerCase().replaceAll('_', ' ')
}

function TokenPriceFields({ prices, change, base = false }: {
  prices: TokenPrices
  change: (values: Partial<TokenPrices>) => void
  base?: boolean
}) {
  return <div className="panel-repeat">
    {priceFields.map(({ key, label, name, required }) => <label key={key}>{label}
      <input name={base ? name : undefined} inputMode="decimal" required={required} value={prices[key]}
        onChange={event => change({ [key]: event.target.value })} />
    </label>)}
  </div>
}

function RuleTimeRanges({ ranges, ruleIndex, change }: {
  ranges: TimeRangeDraft[]
  ruleIndex: number
  change: (ranges: TimeRangeDraft[]) => void
}) {
  function editRange(id: number, values: Partial<Omit<TimeRangeDraft, 'id'>>) {
    change(ranges.map(range => range.id === id ? { ...range, ...values } : range))
  }
  return <>
    {ranges.map((range, index) => <div className="model-price-time-range" key={range.id} role="group" aria-label={`时间段 ${index + 1}`}>
      <DateTimePicker mode="time" label="开始时间" required value={range.startTime}
        onChange={startTime => editRange(range.id, { startTime })} />
      <DateTimePicker mode="time" label={range.endTime && range.startTime && range.endTime < range.startTime ? '结束时间（次日）' : '结束时间'}
        required value={range.endTime} onChange={endTime => editRange(range.id, { endTime })} />
      {ranges.length > 1 && <TooltipButton className="icon danger" tooltip="移除时间段" label={`移除计价区间 ${ruleIndex + 1} 的时间段 ${index + 1}`}
        onClick={() => change(ranges.filter(item => item.id !== range.id))}><TrashIcon aria-hidden="true" /></TooltipButton>}
    </div>)}
    <button type="button" className="chip" onClick={() => change([...ranges, createTimeRangeDraft()])}>
      <PlusIcon aria-hidden="true" />添加时间段
    </button>
  </>
}

export function ModelPriceEditor({ currency, draft, change }: {
  currency: string
  draft: PriceDraft
  change: (draft: PriceDraft) => void
}) {
  const [timezoneNames] = useState(() => {
    const sorted = [...timezones, draft.timezone].sort()
    return [...new Set([defaultPricingTimezone, 'UTC', ...sorted])]
  })

  async function searchTimezones(query: string) {
    const search = timezoneSearchText(query.trim())
    const now = new Date()
    const options = timezoneNames.filter(timezone => timezoneSearchText(timezone).includes(search))
      .map(timezone => ({ value: timezone, label: timezoneOptionLabel(timezone, now) }))
    return { options, total: options.length }
  }

  function editRule(id: number, values: Partial<Omit<RuleDraft, 'id'>>) {
    change({ ...draft, rules: draft.rules.map(rule => rule.id === id ? { ...rule, ...values } : rule) })
  }

  return <>
    <SettingsGroup className="config-section admin-form-group" title="每百万 token 单价" headingLevel="h3"
      actions={<Switch label="配置单价" checked={draft.enabled} onChange={event => change({ ...draft, enabled: event.target.checked })} />}>
      {draft.enabled && <>
        {currency && <small>计价币种 {currency}</small>}
        <label>默认价格名称
          <input value={draft.name} required onChange={event => change({ ...draft, name: event.target.value })} />
        </label>
        <TokenPriceFields prices={draft} change={values => change({ ...draft, ...values })} base />
      </>}
    </SettingsGroup>
    {draft.enabled && <SettingsGroup className="config-section admin-form-group" title="周期价格" headingLevel="h3" actions={
        <button type="button" className="chip" onClick={() => change({ ...draft, rules: [...draft.rules, createRuleDraft()] })}>
          <PlusIcon aria-hidden="true" />添加区间
        </button>
    }>
      {draft.rules.length > 0 && <>
        <div className="model-price-timezone">
          <span className="field-label">计价时区</span>
          <AsyncSelect label="计价时区" selected={{ value: draft.timezone, label: draft.timezone }}
            placeholder="选择时区" sourceKey="pricing-timezones" load={searchTimezones}
            change={option => change({ ...draft, timezone: option.value })} />
        </div>
        {draft.rules.map((rule, index) => <div className="model-price-rule" key={rule.id} role="group" aria-label={`计价区间 ${index + 1}`}>
          <div className="config-heading">
            <ChipSelect label="星期" options={weekdays} value={rule.weekdays.map(String)}
              change={days => editRule(rule.id, { weekdays: days.map(Number) })} />
            <button type="button" className="icon danger" title="移除区间" aria-label={`移除计价区间 ${index + 1}`}
              onClick={() => change({ ...draft, rules: draft.rules.filter(item => item.id !== rule.id) })}><TrashIcon /></button>
          </div>
          <label>区间名称
            <input value={rule.name} required onChange={event => editRule(rule.id, { name: event.target.value })} />
          </label>
          <Switch label="全天" checked={rule.allDay} onChange={event => editRule(rule.id, { allDay: event.target.checked })} />
          {!rule.allDay && <RuleTimeRanges ranges={rule.timeRanges} ruleIndex={index}
            change={timeRanges => editRule(rule.id, { timeRanges })} />}
          <TokenPriceFields prices={rule} change={values => editRule(rule.id, values)} />
        </div>)}
      </>}
    </SettingsGroup>}
  </>
}
