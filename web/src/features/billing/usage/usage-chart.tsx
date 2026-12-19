import { Temporal } from '@js-temporal/polyfill'
import { ChevronLeft, ChevronRight } from 'lucide-react'
import { useState } from 'react'
import { accountDate } from '../../../shared/lib/account-time'
import type { UsageDay } from '../../../rpc/cloud/v1/observability_pb'

const metrics = {count: '请求数', tokens: 'Token'}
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
  const label = (date: Temporal.PlainDate) => date.toLocaleString('zh-CN', {dateStyle: 'long'})
  return <section className="usage-chart" aria-label="用量历史记录">
    <div className="usage-line">
      <div role="group" aria-label="统计周期">
        {[7, 30].map(n => <button type="button" key={n} aria-pressed={n === length} onClick={() => setLength(n)}>{n} 天</button>)}
      </div>
      <select aria-label="统计指标" value={metric} onChange={event => setMetric(event.currentTarget.value as Metric)}>
        <option value="count">请求数</option><option value="tokens">Token</option>
      </select>
    </div>
    <div className="usage-line">
      <span>{label(first)} – {label(last)}</span>
      <div className="inline">
        <button type="button" className="icon" aria-label="上一时段" disabled={!previous}
          onClick={() => change(first.subtract({days: 1}).toString())}><ChevronLeft /></button>
        <button type="button" className="icon" aria-label="下一时段" disabled={Temporal.PlainDate.compare(last, latest) >= 0}
          onClick={() => change(Temporal.PlainDate.compare(next, latest) >= 0 ? '' : next.toString())}><ChevronRight /></button>
      </div>
    </div>
    <div className="usage-bars" onPointerLeave={() => select('')} onBlur={() => select('')}>
      {values.map(({date, ...counts}, i) => {
        const amount = counts[metric]
        const height = maximum ? Number(amount) / Number(maximum) * 100 : 0
        const tick = i === 0 || i === values.length - 1 || values.length > 5 && i === Math.floor(values.length / 2)
        return <button key={date} type="button" onPointerEnter={() => select(date)} onFocus={() => select(date)}
          onClick={() => select(date)} aria-label={date + ' ' + metrics[metric] + ' ' + amount.toLocaleString()}>
          <span style={{height: height + '%'}} />
          {tick && <small>{date.slice(5).replace('-', '/')}</small>}
        </button>
      })}
    </div>
    <p>{day ? day.date : '合计'} · {metrics[metric]} <strong>{(day?.[metric] ?? total).toLocaleString()}</strong></p>
  </section>
}
