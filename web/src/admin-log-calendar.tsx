import { useLayoutEffect, useRef, useState, type CSSProperties, type KeyboardEvent } from 'react'
import { ChevronLeft, ChevronRight } from 'lucide-react'
import type { UsageDay } from './rpc/clara/v1/observability_pb'

function localDate(value:Date) {
  const y=value.getFullYear()
  const m=String(value.getMonth()+1).padStart(2,'0')
  const d=String(value.getDate()).padStart(2,'0')
  return `${y}-${m}-${d}`
}

function moveDay(date:string, offset:number) {
  const day=new Date(date+'T00:00:00Z')
  day.setUTCDate(day.getUTCDate()+offset)
  return day.toISOString().slice(0,10)
}

function dayLabel(day:UsageDay) {
  return `${day.date} · ${day.count.toLocaleString()} 请求 · ${day.tokens.toLocaleString()} token`
}

export function Heatmap({days,from,until,end,change}: {
  days:UsageDay[];from:bigint;until:bigint;end:string;change:(end:string)=>void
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
  const latest=localDate(until?new Date(Number(until)-1):new Date())
  const earliest=from?localDate(new Date(Number(from))):''
  const byTokens=days.some(day=>day.tokens>0n)
  const max=days.reduce((n,day)=>Math.max(n,Number(byTokens?day.tokens:day.count)),1)
  const offset=(new Date(first+'T00:00:00Z').getUTCDay()+6)%7
  const weeks=Math.ceil((days.length+offset)/7)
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

  return <section className="log-heatmap" aria-label="用量热力图">
    <header className="heat-heading">
      <div><h2>用量热力图</h2><small>本地日期 · {byTokens?'token':'请求数'}</small></div>
      <div className="heat-navigation">
        <button className="icon" type="button" aria-label="上一年" disabled={!!earliest && first<=earliest} onClick={()=>change(moveDay(first,-1))}><ChevronLeft /></button>
        <small>{first} 至 {last}</small>
        <button className="icon" type="button" aria-label="下一年" disabled={!end||last>=latest} onClick={()=>{
          const next=moveDay(last,365)
          change(next>=latest?'':next)
        }}><ChevronRight /></button>
      </div>
    </header>
    <div ref={scroller} className="heat-calendar" role="region" aria-label="按日统计">
      <div ref={grid} className="heat-grid" style={{'--heat-weeks':weeks} as CSSProperties}>
        {['一','二','三','四','五','六','日'].map((label,i)=>
          <span className="heat-weekday" key={label} style={{gridColumn:1,gridRow:i+2}}>{label}</span>)}
        {days.map((day,i)=>{
          const monthStart=i===0?nextMonth<0||column(nextMonth)>3:day.date.endsWith('-01')
          const week=column(i)
          return monthStart&&<span className="heat-month" key={day.date} style={{gridColumn:week,gridRow:1,justifySelf:week===weeks+1?'end':undefined}}>{Number(day.date.slice(5,7))} 月</span>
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
    <small className="heat-description">{selectedDay?dayLabel(selectedDay):'选择日期查看请求数和 token 用量'}</small>
  </section>
}
