import { locale, t } from '../../../../web/src/shared/i18n'
import { useLayoutEffect, useRef, useState, type CSSProperties, type KeyboardEvent } from 'react'
import { ChevronLeft, ChevronRight } from 'lucide-react'
import { accountDate } from '../../../../web/src/shared/lib/account-time'
import type { UsageDay } from '../../../../web/src/rpc/cloud/v1/observability_pb'

function moveDay(date:string, offset:number) {
  const day=new Date(date+'T00:00:00Z')
  day.setUTCDate(day.getUTCDate()+offset)
  return day.toISOString().slice(0,10)
}

function dayLabel(day:UsageDay) {
  return t('admin.logs.day', {
    date: day.date, requests: t('admin.logs.requestsCount', {count: day.count}), tokens: t('admin.logs.tokensCount', {count: day.tokens}),
  })
}

export function Heatmap({days,from,until,end,timezone,change}: {
  days:UsageDay[];from:bigint;until:bigint;end:string;timezone:string;change:(end:string)=>void
}) {
  const [selected,setSelected]=useState('')
  const grid=useRef<HTMLDivElement>(null)
  const scroller=useRef<HTMLDivElement>(null)
  const first=days[0]?.date??''
  const last=days.at(-1)?.date??''
  useLayoutEffect(()=>{
    const node=scroller.current
    const calendar=grid.current
    if (!node || !calendar) return
    let maxScrollLeft=node.scrollWidth-node.clientWidth
    node.scrollLeft=maxScrollLeft
    const resize=new ResizeObserver(()=>{
      const atLatest=node.scrollLeft>=maxScrollLeft-1
      maxScrollLeft=node.scrollWidth-node.clientWidth
      if (atLatest) node.scrollLeft=maxScrollLeft
    })
    resize.observe(node)
    resize.observe(calendar)
    return ()=>resize.disconnect()
  },[first,last])
  if (!first) return null
  const latest=accountDate(until ? until - 1n : Date.now(), timezone).toString()
  const earliest=from ? accountDate(from, timezone).toString() : ''
  const byTokens=days.some(day=>day.tokens>0n)
  const max=days.reduce((n,day)=>Math.max(n,Number(byTokens?day.tokens:day.count)),1)
  const offset=(new Date(first+'T00:00:00Z').getUTCDay()+6)%7
  const weeks=Math.ceil((days.length+offset)/7)
  const monthFormat = new Intl.DateTimeFormat(locale(), {month: 'short', timeZone: 'UTC'})
  const weekdayFormat = new Intl.DateTimeFormat(locale(), {weekday: 'narrow', timeZone: 'UTC'})
  const selectedDay=days.find(day=>day.date===selected)
  const nextMonth=days.findIndex(day=>day.date.slice(0,7)!==first.slice(0,7))
  const column=(index:number)=>Math.floor((index+offset)/7)+2

  function move(event:KeyboardEvent<HTMLButtonElement>,index:number) {
    const delta:Record<string,number>={ArrowLeft:-7,ArrowRight:7,ArrowUp:-1,ArrowDown:1}
    const step=delta[event.key]
    if (step===undefined) return
    event.preventDefault()
    const next=days[index+step]
    if (!next) return
    const button=grid.current?.querySelector<HTMLButtonElement>(`[data-day="${next.date}"]`)
    button?.focus({preventScroll:true})
    button?.scrollIntoView({block:'nearest',inline:'nearest'})
  }

  return <section className="log-heatmap" aria-label={t('admin.logs.heatmap')}>
    <header className="heat-heading">
      <div><h2>{t('admin.logs.heatmap')}</h2><small>{t('admin.logs.local', {metric: byTokens ? t('billing.usage.tokenCount') : t('admin.logs.requests')})}</small></div>
      <div className="heat-navigation">
        <button className="icon" type="button" aria-label={t('admin.logs.previousYear')} disabled={!!earliest && first<=earliest} onClick={()=>change(moveDay(first,-1))}><ChevronLeft /></button>
        <small>{t('admin.logs.dates', {first, last})}</small>
        <button className="icon" type="button" aria-label={t('admin.logs.nextYear')} disabled={!end||last>=latest} onClick={()=>{
          const next=moveDay(last,365)
          change(next>=latest?'':next)
        }}><ChevronRight /></button>
      </div>
    </header>
    <div ref={scroller} className="heat-calendar" role="region" aria-label={t('admin.logs.byDay')}>
      <div ref={grid} className="heat-grid" style={{'--heat-weeks':weeks} as CSSProperties}>
        {Array.from({length: 7}, (_, i) =>
          <span className="heat-weekday" key={i} style={{gridColumn:1,gridRow:i+2}}>
            {weekdayFormat.format(new Date(moveDay(first, i - offset)))}
          </span>)}
        {days.map((day,i)=>{
          const monthStart=i===0?nextMonth<0||column(nextMonth)>3:day.date.endsWith('-01')
          const week=column(i)
          return monthStart&&<span className="heat-month" key={day.date} style={{gridColumn:week,gridRow:1,justifySelf:week===weeks+1?'end':'start'}}>{monthFormat.format(new Date(day.date))}</span>
        })}
        {days.map((day,i)=>{
          const level=Math.ceil(Number(byTokens?day.tokens:day.count)*4/max)
          const label=dayLabel(day)
          return <div className="heat-day" key={day.date} style={{gridColumn:column(i),gridRow:(i+offset)%7+2}}>
            <button type="button" className={`heat-cell heat-${level}`} data-day={day.date} title={label} aria-label={label}
              aria-pressed={selectedDay===day} tabIndex={(selectedDay?.date??last)===day.date?0:-1}
              onClick={()=>setSelected(day.date)} onFocus={()=>setSelected(day.date)} onKeyDown={event=>move(event,i)} />
          </div>
        })}
      </div>
    </div>
    {selectedDay && <small className="heat-description">{dayLabel(selectedDay)}</small>}
  </section>
}
