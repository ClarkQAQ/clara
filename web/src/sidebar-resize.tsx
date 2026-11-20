import { useLayoutEffect, useRef, useState, type PointerEvent } from 'react'

const widthKey='clara.sidebar.width'
const desktopDefaultWidth=288
const mobileDefaultWidth=224
const mobileBreakpoint=760
export const mobileNavigation=`(max-width: ${mobileBreakpoint}px)`

function savedWidth() {
  const width=Number(localStorage.getItem(widthKey))
  return Number.isFinite(width)&&width>0?width:undefined
}

export function SidebarResize() {
  const separator=useRef<HTMLDivElement>(null)
  const [viewport,setViewport]=useState(()=>window.innerWidth)
  const [preferred,setPreferred]=useState(savedWidth)
  const [preview,setPreview]=useState<number>()
  const drag=useRef<{id:number;x:number;width:number}>(null)
  const mobile=viewport<=mobileBreakpoint
  const max=Math.max(0,Math.min(480,viewport-(mobile?80:400)))
  const min=Math.min(180,max)
  const clamp=(width:number)=>Math.round(Math.max(min,Math.min(max,width)))
  const width=clamp(preview??preferred??(mobile?mobileDefaultWidth:desktopDefaultWidth))

  useLayoutEffect(()=>{
    function measure() {
      setViewport(window.innerWidth)
    }
    window.addEventListener('resize',measure)
    return ()=>window.removeEventListener('resize',measure)
  },[])

  useLayoutEffect(()=>{
    separator.current?.closest<HTMLElement>('.shell')?.style.setProperty('--side',width+'px')
  },[width])

  function save(next:number) {
    setPreferred(next)
    localStorage.setItem(widthKey,String(next))
  }

  function reset() {
    setPreferred(undefined)
    localStorage.removeItem(widthKey)
  }

  function move(event:PointerEvent<HTMLDivElement>) {
    const start=drag.current
    if(start?.id!==event.pointerId) return
    setPreview(clamp(start.width+event.clientX-start.x))
  }

  function finish(event:PointerEvent<HTMLDivElement>,commit:boolean) {
    const start=drag.current
    if(start?.id!==event.pointerId) return
    drag.current=null
    setPreview(undefined)
    if(commit) {
      const next=clamp(start.width+event.clientX-start.x)
      if(next!==clamp(start.width)) save(next)
    }
  }

  return <div ref={separator} className="sidebar-resize" role="separator" aria-label="调整侧栏宽度" aria-orientation="vertical"
    aria-controls="workspace-sidebar" aria-valuemin={min} aria-valuemax={max} aria-valuenow={width}
    aria-description="按 Enter 恢复默认宽度" title="双击恢复默认宽度"
    data-resizing={preview!==undefined} tabIndex={0} onDoubleClick={reset}
    onPointerDown={event=>{
      if(event.button!==0 || drag.current || min===max) return
      event.preventDefault()
      event.currentTarget.setPointerCapture(event.pointerId)
      drag.current={id:event.pointerId,x:event.clientX,width}
      setPreview(width)
    }}
    onPointerMove={move}
    onPointerUp={event=>finish(event,true)}
    onPointerCancel={event=>finish(event,false)}
    onLostPointerCapture={event=>finish(event,false)}
    onKeyDown={event=>{
      if(drag.current) return
      if(event.key==='Enter') {
        event.preventDefault()
        reset()
        return
      }
      const next={ArrowLeft:width-12,ArrowRight:width+12,Home:min,End:max}[event.key]
      if(next===undefined) return
      event.preventDefault()
      const resized=clamp(next)
      if(resized!==width) save(resized)
    }}
  />
}
