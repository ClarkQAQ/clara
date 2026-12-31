import { t } from '../../../../web/src/shared/i18n'
import { useState, type Ref } from 'react'
import { createRuleDraft, createTimeRangeDraft, defaultPricingTimezone, type PriceDraft, type RuleDraft, type TimeRangeDraft, type TokenPrices } from './admin-model-pricing-values'
import { DateTimePicker } from '../../../../web/src/shared/ui/date/date-time-picker'
import { AsyncSelect } from '../../../../web/src/shared/ui/dropdown'
import { ChipSelect, Switch } from '../../../../web/src/shared/ui/form-controls'
import { PlusIcon, TrashIcon } from '../../../../web/src/shared/ui/openai-icons'
import { TooltipButton } from '../../../../web/src/shared/ui/tooltip'
import { ModelSection } from '../models/model-section'
import './admin-model-pricing.css'

const timezones = Intl.supportedValuesOf?.('timeZone') ?? []
const weekdays = () => [t('admin.weekday.mon'), t('admin.weekday.tue'), t('admin.weekday.wed'), t('admin.weekday.thu'), t('admin.weekday.fri'), t('admin.weekday.sat'), t('admin.weekday.sun')]
  .map((label, index) => ({ value: String(index + 1), label }))
const priceFields = [
  { key: 'input', get label() { return t('admin.pricing.input') }, name: 'inputPrice', required: true },
  { key: 'cacheRead', get label() { return t('admin.pricing.cache') }, name: 'cachePrice', required: false },
  { key: 'output', get label() { return t('admin.pricing.output') }, name: 'outputPrice', required: true },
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

function RuleTimeRanges({ ranges, ruleIndex, timezone, change }: {
  ranges: TimeRangeDraft[]
  ruleIndex: number
  timezone: string
  change: (ranges: TimeRangeDraft[]) => void
}) {
  function editRange(id: number, values: Partial<Omit<TimeRangeDraft, 'id'>>) {
    change(ranges.map(range => range.id === id ? { ...range, ...values } : range))
  }
  return <>
    {ranges.map((range, index) => <div className="model-price-time-range" key={range.id} role="group" aria-label={t('admin.pricing.range', {index: index + 1})}>
      <DateTimePicker mode="time" label={t('admin.startTime')} timezone={timezone} required value={range.startTime}
        onChange={startTime => editRange(range.id, { startTime })} />
      <DateTimePicker mode="time" label={range.endTime && range.startTime && range.endTime < range.startTime ? t('admin.pricing.nextDay') : t('admin.endTime')}
        timezone={timezone} required value={range.endTime} onChange={endTime => editRange(range.id, { endTime })} />
      {ranges.length > 1 && <TooltipButton className="icon danger" tooltip={t('admin.pricing.removeRange')} label={t('admin.pricing.removeRangeAt', {period: ruleIndex + 1, range: index + 1})}
        onClick={() => change(ranges.filter(item => item.id !== range.id))}><TrashIcon aria-hidden="true" /></TooltipButton>}
    </div>)}
    <button type="button" className="chip" onClick={() => change([...ranges, createTimeRangeDraft()])}>
      <PlusIcon aria-hidden="true" />{t('admin.pricing.addRange')}
    </button>
  </>
}

export function ModelPriceEditor({ currency, draft, change, priceRef, recurringRef }: {
  currency: string
  draft: PriceDraft
  change: (draft: PriceDraft) => void
  priceRef: Ref<HTMLDivElement>
  recurringRef: Ref<HTMLDivElement>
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

  const unit = <small>{currency && t('admin.pricing.currency') + ' ' + currency + ' · '}{t('admin.pricing.million')}</small>
  return <>
    <ModelSection title={t('column.price')} ref={priceRef}>
      <Switch label={t('admin.pricing.configure')} checked={draft.enabled} onChange={event => change({ ...draft, enabled: event.target.checked })} />
      {draft.enabled && <>
        {unit}
        <label>{t('admin.pricing.defaultName')}
          <input value={draft.name} required onChange={event => change({ ...draft, name: event.target.value })} />
        </label>
        <TokenPriceFields prices={draft} change={values => change({ ...draft, ...values })} base />
      </>}
    </ModelSection>
    {draft.enabled && <ModelSection title={t('admin.pricing.recurring')} ref={recurringRef}>
      <button type="button" className="chip" onClick={() => change({ ...draft, rules: [...draft.rules, createRuleDraft()] })}>
        <PlusIcon aria-hidden="true" />{t('admin.pricing.addPeriod')}
      </button>
      {draft.rules.length > 0 && <>
        {unit}
        <div className="model-price-timezone">
          <span className="field-label">{t('admin.pricing.timezone')}</span>
          <AsyncSelect label={t('admin.pricing.timezone')} selected={{ value: draft.timezone, label: draft.timezone }}
            placeholder={t('admin.pricing.selectTimezone')} sourceKey="pricing-timezones" load={searchTimezones}
            change={option => change({ ...draft, timezone: option.value })} />
        </div>
        {draft.rules.map((rule, index) => <div className="model-price-rule" key={rule.id} role="group" aria-label={t('admin.pricing.period', {index: index + 1})}>
          <div className="config-heading">
            <ChipSelect label={t('admin.pricing.weekdays')} options={weekdays()} value={rule.weekdays.map(String)}
              change={days => editRule(rule.id, { weekdays: days.map(Number) })} />
            <button type="button" className="icon danger" title={t('admin.pricing.remove')} aria-label={t('admin.pricing.removePeriod', {index: index + 1})}
              onClick={() => change({ ...draft, rules: draft.rules.filter(item => item.id !== rule.id) })}><TrashIcon /></button>
          </div>
          <label>{t('admin.pricing.periodName')}
            <input value={rule.name} required onChange={event => editRule(rule.id, { name: event.target.value })} />
          </label>
          <Switch label={t('admin.pricing.allDay')} checked={rule.allDay} onChange={event => editRule(rule.id, { allDay: event.target.checked })} />
          {!rule.allDay && <RuleTimeRanges ranges={rule.timeRanges} ruleIndex={index} timezone={draft.timezone}
            change={timeRanges => editRule(rule.id, { timeRanges })} />}
          <TokenPriceFields prices={rule} change={values => editRule(rule.id, values)} />
        </div>)}
      </>}
    </ModelSection>}
  </>
}
