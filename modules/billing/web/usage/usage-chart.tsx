import { locale, t } from '../../../../web/src/shared/i18n'
import { Temporal } from '@js-temporal/polyfill'
import { ChevronLeft, ChevronRight } from 'lucide-react'
import { useState } from 'react'
import { accountDate } from '../../../../web/src/shared/lib/account-time'
import type { UsageDay } from '../../../../web/src/rpc/cloud/v1/observability_pb'

const metrics = {
  get count() { return t('billing.usage.requests') },
  get tokens() { return t('billing.usage.tokenCount') },
}
type Metric = keyof typeof metrics

export function usagePeriod(days: UsageDay[], length: number, metric: Metric) {
  const values = days.slice(-length)
  const maximum = values.reduce((max, day) => day[metric] > max ? day[metric] : max, 0n)
  const total = values.reduce((sum, day) => sum + day[metric], 0n)
  return {values, maximum, total}
}

export function UsageChart({days, from, until, timezone, change}: {
  days: UsageDay[]; from: bigint; until: bigint; timezone: string; change: (end: string) => void
}) {
  const [length, setLength] = useState(7)
  const [metric, setMetric] = useState<Metric>('count')
  const [selected, select] = useState('')
  const {values, maximum, total} = usagePeriod(days, length, metric)
  if (!values.length) return null
  const first = Temporal.PlainDate.from(values[0].date)
  const last = Temporal.PlainDate.from(values[values.length - 1].date)
  const latest = accountDate(until ? until - 1n : Date.now(), timezone)
  const previous = !from || Temporal.PlainDate.compare(first, accountDate(from, timezone)) > 0
  const next = last.add({days: length})
  const day = values.find(item => item.date === selected)
  const label = (date: Temporal.PlainDate) => date.toLocaleString(locale(), {dateStyle: 'long'})
  return <section className="usage-chart" aria-label={t('billing.usage.history')}>
    <div className="usage-line">
      <div role="group" aria-label={t('billing.usage.period')}>
        {[7, 30].map(n => <button type="button" key={n} aria-pressed={n === length} onClick={() => setLength(n)}>{t('billing.usage.days', {count: n})}</button>)}
      </div>
      <select aria-label={t('billing.usage.metric')} value={metric} onChange={event => setMetric(event.currentTarget.value as Metric)}>
        <option value="count">{metrics.count}</option><option value="tokens">{metrics.tokens}</option>
      </select>
    </div>
    <div className="usage-line">
      <span>{label(first)} – {label(last)}</span>
      <div className="inline">
        <button type="button" className="icon" aria-label={t('billing.usage.previous')} disabled={!previous}
          onClick={() => change(first.subtract({days: 1}).toString())}><ChevronLeft /></button>
        <button type="button" className="icon" aria-label={t('billing.usage.next')} disabled={Temporal.PlainDate.compare(last, latest) >= 0}
          onClick={() => change(Temporal.PlainDate.compare(next, latest) >= 0 ? '' : next.toString())}><ChevronRight /></button>
      </div>
    </div>
    <div className="usage-bars" onPointerLeave={() => select('')} onBlur={() => select('')}>
      {values.map(({date, ...counts}, i) => {
        const amount = counts[metric]
        const height = maximum ? Number(amount) / Number(maximum) * 100 : 0
        const tick = i === 0 || i === values.length - 1 || values.length > 5 && i === Math.floor(values.length / 2)
        return <button key={date} type="button" onPointerEnter={() => select(date)} onFocus={() => select(date)}
          onClick={() => select(date)} aria-label={date + ' ' + metrics[metric] + ' ' + amount.toLocaleString(locale())}>
          <span style={{height: height + '%'}} />
          {tick && <small>{date.slice(5).replace('-', '/')}</small>}
        </button>
      })}
    </div>
    <p>{day ? day.date : t('billing.usage.total')} · {metrics[metric]} <strong>{(day?.[metric] ?? total).toLocaleString(locale())}</strong></p>
  </section>
}
