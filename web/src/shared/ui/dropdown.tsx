import { t } from '../i18n'
import { useEffect, useId, useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode, type RefObject } from 'react'
import { Check, ChevronDown, Search } from 'lucide-react'
import { errorMessage } from '../errors/errors'

export type DropdownOption = {value:string;label:string;candidate?:number;keyId?:string}
export type LoadOptions = (search:string,offset:number,signal:AbortSignal)=>Promise<{
  options:DropdownOption[];nextOffset?:number;total:number
}>

export function filterDropdownOptions(options:readonly DropdownOption[],query:string) {
  const normalize=(value:string)=>value.normalize('NFKC').toLowerCase().replaceAll('_',' ')
  const search=normalize(query.trim())
  return options.filter(option=>normalize(option.label).includes(search) || normalize(option.value).includes(search))
}

export function useDropdownOptions(open:boolean,query:string,sourceKey:string,load?:LoadOptions) {
  const read=useRef(load)
  read.current=load
  const request=useRef<AbortController>(null)
  const [state,setState]=useState<{key:string;options:DropdownOption[];next?:number;total?:number;failure?:unknown;busy:boolean}>()
  const key=JSON.stringify([sourceKey,query])
  const current=state?.key===key?state:undefined
  const remote=!!load

  async function fetchPage(offset:number) {
    if(!read.current || request.current)return
    const controller=new AbortController()
    request.current=controller
    setState(previous=>({key,options:offset && previous?.key===key?previous.options:[],next:offset,total:previous?.key===key?previous.total:undefined,busy:true}))
    try {
      const result=await read.current(query,offset,controller.signal)
      if(controller.signal.aborted)return
      setState(previous=>{
        const options=offset && previous?.key===key?previous.options:[]
        const merged=new Map(options.map(option=>[option.value,option]))
        for(const option of result.options)merged.set(option.value,option)
        return {key,options:[...merged.values()],next:result.nextOffset,total:result.total,busy:false}
      })
    } catch(reason) {
      if(!controller.signal.aborted)setState(previous=>({key,options:previous?.key===key?previous.options:[],
        next:offset,failure:reason,busy:false}))
    } finally {
      if(request.current===controller)request.current=null
    }
  }

  useEffect(()=>{
    if(!open || !remote)return
    setState({key,options:[],busy:true})
    const timer=window.setTimeout(()=>void fetchPage(0),query?180:0)
    return ()=>{
      window.clearTimeout(timer)
      request.current?.abort()
      request.current=null
    }
  },[key,open,remote])
  return {
    options:current?.options??[],total:current?.total,error:current?.failure ? errorMessage(current.failure) : undefined,busy:open&&remote&&(!current||current.busy),
    more:current?.next!==undefined && !current.busy?()=>void fetchPage(current.next!):undefined,
  }
}

export function FloatingOptions({anchor,root,close,id,label,children,minWidth=176,fitContent=false,placement,className,role}: {
  anchor:RefObject<HTMLElement|null>;root:RefObject<HTMLElement|null>;close:()=>void;id:string;label:string;children:ReactNode;minWidth?:number;
  fitContent?:boolean;placement?:'side'|'vertical';className?:string;role?:'dialog'
}) {
  const popup=useRef<HTMLDivElement>(null)
  const closeRef=useRef(close)
  const reposition=useRef<()=>void>(null)
  closeRef.current=close
  useLayoutEffect(()=>{
    const menu=popup.current
    const trigger=anchor.current
    if(!menu || !trigger)return
    menu.showPopover()
    function position() {
      if(!menu || !trigger)return
      const rect=trigger.getBoundingClientRect()
      const viewport=window.visualViewport
      const left=viewport?.offsetLeft??0
      const top=viewport?.offsetTop??0
      const width=viewport?.width??window.innerWidth
      const height=viewport?.height??window.innerHeight
      const style=fitContent ? getComputedStyle(menu) : undefined
      const inset=(edge: 'top' | 'right' | 'bottom' | 'left')=>Math.max(8, Number.parseFloat(style?.getPropertyValue('--popup-safe-'+edge) || '0'))
      const leftInset=inset('left')
      const rightInset=inset('right')
      const dialog=trigger.closest('.model-editor')
      const footer=dialog?.querySelector('.panel-edit > .panel-actions')?.getBoundingClientRect()
      const header=dialog?.querySelector('.dialog-content > header')?.getBoundingClientRect()
      const lower=Math.min(top+height-(fitContent ? inset('bottom') : 0),footer?.top??Infinity)
      const upper=Math.max(top+(fitContent ? inset('top') : 0),header?.bottom??-Infinity)
      if(!trigger.getClientRects().length || rect.bottom<=upper || rect.top>=lower){closeRef.current();return}
      const menuWidth=Math.min(width-leftInset-rightInset,placement ? minWidth : Math.max(minWidth,rect.width))
      menu.style.width=menuWidth+'px'
      if(placement==='side') {
        const right=rect.right+6
        const before=rect.left-menuWidth-6
        if(right+menuWidth<=left+width-rightInset || before>=left+leftInset) {
          menu.style.maxHeight=(lower-upper)+'px'
          menu.style.left=(right+menuWidth<=left+width-rightInset ? right : before)+'px'
          menu.style.top=Math.max(upper,Math.min(rect.top,lower-menu.offsetHeight))+'px'
          return
        }
      }
      const below=lower-rect.bottom-6
      const above=rect.top-upper-6
      const items=menu.querySelector('.dropdown-items')
      const search=menu.querySelector('.dropdown-search')
      const naturalHeight=fitContent ? (menu.firstElementChild?.scrollHeight??0)+10
        : (items?.scrollHeight??0)+(search?.getBoundingClientRect().height??0)+18
      // Keep the same side as the device card grows from its loading state.
      const flip=above>below && (placement!==undefined || below<(fitContent ? naturalHeight : Math.min(160,naturalHeight)))
      menu.style.maxHeight=Math.max(0,Math.min(fitContent ? Infinity : 270,flip?above:below))+'px'
      menu.style.left=Math.min(Math.max(left+leftInset,rect.left),left+width-menuWidth-rightInset)+'px'
      menu.style.top=(flip?rect.top-menu.offsetHeight-5:rect.bottom+5)+'px'
      if(fitContent)menu.dataset.side=flip?'above':'below'

    }
    function outside(event:PointerEvent) {
      const node=event.target as Node
      if(!root.current?.contains(node) && !menu?.contains(node))closeRef.current()
    }
    const resize=new ResizeObserver(position)
    resize.observe(trigger)
    resize.observe(menu)
    const intersection=fitContent ? new IntersectionObserver(([entry])=>{
      if(!entry.isIntersecting)closeRef.current()
    }) : undefined
    intersection?.observe(trigger)
    reposition.current=position
    position()
    document.addEventListener('pointerdown',outside,true)
    window.addEventListener('scroll',position,true)
    window.addEventListener('resize',position)
    window.visualViewport?.addEventListener('resize',position)
    window.visualViewport?.addEventListener('scroll',position)
    return ()=>{
      reposition.current=null
      resize.disconnect()
      intersection?.disconnect()
      menu.hidePopover()
      document.removeEventListener('pointerdown',outside,true)
      window.removeEventListener('scroll',position,true)
      window.removeEventListener('resize',position)
      window.visualViewport?.removeEventListener('resize',position)
      window.visualViewport?.removeEventListener('scroll',position)
    }
  },[anchor,root,minWidth,fitContent,placement])
  useLayoutEffect(()=>{reposition.current?.()})
  return <div ref={popup} id={id} aria-label={label} role={role} tabIndex={role === 'dialog' ? -1 : undefined}
    className={className ? 'dropdown-float '+className : 'dropdown-float'} popover="manual">{children}</div>
}

export function DropdownItems({id,options,index,select,selected,multiple=false,loading,error,more}: {
  id:string;options:DropdownOption[];index:number;select:(option:DropdownOption)=>void;
  selected?:string;multiple?:boolean;loading?:boolean;error?:string;more?:()=>void
}) {
  const scroll=useRef<HTMLDivElement>(null)
  useEffect(()=>{
    const container=scroll.current
    const item=document.getElementById(id+'-'+index)
    if(!container || !item)return
    const box=container.getBoundingClientRect()
    const target=item.getBoundingClientRect()
    if(target.top<box.top)container.scrollTop+=target.top-box.top
    if(target.bottom>box.bottom)container.scrollTop+=target.bottom-box.bottom
  },[id,index])
  return <div ref={scroll} className="dropdown-items" onScroll={event=>{
    const {scrollTop,scrollHeight,clientHeight}=event.currentTarget
    if(!error && more && scrollHeight-scrollTop-clientHeight<52)more()
  }}>
    <div id={id} role="listbox" aria-multiselectable={multiple||undefined}>
      {options.map((option,i)=><button type="button" key={option.value} id={id+'-'+i} role="option" aria-selected={selected===option.value}
        tabIndex={-1} data-active={i===index} onPointerDown={event=>event.preventDefault()}
        onClick={()=>select(option)}><span>{option.label}</span>{selected===option.value && <Check />}</button>)}
    </div>
    {loading && <p role="status">{t('library.loading')}</p>}
    {error && <p className="error" role="alert">{error}</p>}
    {!options.length && !loading && !error && <p className="subtle">{t('shared.noMatches')}</p>}
    {more && <button className="dropdown-more" type="button" onClick={more}>{error?t('common.retry'):t('knowledge.loadMore')}</button>}
  </div>
}

export function dropdownKey(event:KeyboardEvent,index:number,count:number,setIndex:(index:number)=>void,select:(index:number)=>void,close:()=>void,more?:()=>void) {
  if(event.nativeEvent.isComposing || event.keyCode===229)return
  switch(event.key) {
    case 'Tab':
      close()
      break
    case 'Escape':
      event.preventDefault()
      event.stopPropagation()
      close()
      break
    case 'ArrowDown':
    case 'ArrowUp':
      event.preventDefault()
      if(!count)break
      if(event.key==='ArrowDown' && index===count-1 && more){more();break}
      setIndex((index+(event.key==='ArrowDown'?1:-1)+count)%count)
      break
    case 'Enter':
      event.preventDefault()
      if(count)select(index)
      break
  }
}

type SelectProps = {
  id?:string;label:string;selected?:DropdownOption;placeholder:string;change:(option:DropdownOption)=>void;disabled?:boolean
}

export function SearchSelect(props:SelectProps & {options:readonly DropdownOption[]}) {
  return <SearchableSelect {...props} />
}

export function AsyncSelect(props:SelectProps & {sourceKey:string;load:LoadOptions;compact?:boolean}) {
  return <SearchableSelect {...props} />
}

function SearchableSelect({id:controlId,label,selected,placeholder,options,sourceKey='',load,change,disabled=false,compact=false}: SelectProps & {
  options?:readonly DropdownOption[];sourceKey?:string;load?:LoadOptions;compact?:boolean
}) {
  const id=useId()
  const root=useRef<HTMLDivElement>(null)
  const trigger=useRef<HTMLButtonElement>(null)
  const input=useRef<HTMLInputElement>(null)
  const [open,setOpen]=useState(false)
  const [query,setQuery]=useState('')
  const [index,setIndex]=useState(0)
  const page=useDropdownOptions(open,query,sourceKey,load)
  const choices=open && options?filterDropdownOptions(options,query):page.options
  const active=Math.min(index,Math.max(0,choices.length-1))
  useEffect(()=>{if(open)input.current?.focus({preventScroll:true})},[open])
  function pick(option:DropdownOption) {
    setOpen(false)
    trigger.current?.focus({preventScroll:true})
    change(option)
  }
  return <div ref={root} className={'async-select'+(compact?' async-select-compact':'')}>
    <button id={controlId} ref={trigger} className="async-select-trigger" type="button" aria-label={label} aria-haspopup="listbox" aria-expanded={open}
      aria-controls={open?id:undefined} disabled={disabled} onClick={()=>{
        if(open){setOpen(false);return}
        setQuery('')
        setIndex(0)
        setOpen(true)
      }} onKeyDown={event=>{if(event.key==='ArrowDown' && !open){event.preventDefault();trigger.current?.click()}}}>
      {!compact && <span>{selected?.label||placeholder}</span>}<ChevronDown aria-hidden="true" />
    </button>
    {open && !disabled && <FloatingOptions anchor={trigger} root={root} close={()=>setOpen(false)} id={id+'-popup'} label={label} minWidth={compact?300:176}>
      <label className="dropdown-search"><Search aria-hidden="true" /><input ref={input} role="combobox" aria-label={t('shared.search', { label })}
        aria-expanded="true" aria-controls={id} aria-autocomplete="list" aria-activedescendant={choices.length?id+'-'+active:undefined}
        value={query} maxLength={255} autoComplete="off" placeholder={t('shared.searchOptions')} onChange={event=>{setQuery(event.target.value);setIndex(0)}}
        onKeyDown={event=>dropdownKey(event,active,choices.length,setIndex,index=>pick(choices[index]),()=>{
          setOpen(false)
          if(event.key==='Escape')trigger.current?.focus({preventScroll:true})
        },page.more)} /></label>
      <DropdownItems id={id} options={choices} index={active} select={pick} selected={selected?.value}
        loading={page.busy} error={page.error} more={page.more} />
    </FloatingOptions>}
  </div>
}
