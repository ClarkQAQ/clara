import { t } from '../i18n'
import { useId, useRef, useState, type ComponentProps } from 'react'
import { ChevronDown, X } from 'lucide-react'
import { DropdownItems, FloatingOptions, dropdownKey, useDropdownOptions, type DropdownOption, type LoadOptions } from './dropdown'

export function RoundedTextarea(props: ComponentProps<'textarea'>) {
  return <span className="rounded-textarea">
    <textarea {...props} />
  </span>
}

export function Switch({label,visuallyHiddenLabel,...props}: Omit<ComponentProps<'input'>,'type'|'role'> & {label:string;visuallyHiddenLabel?:boolean}) {
  return <label className="field-switch">
    {!visuallyHiddenLabel && <span>{label}</span>}
    <input type="checkbox" role="switch" aria-label={label} {...props} />
    <span className="switch-track" aria-hidden="true" />
  </label>
}

export function ChipSelect({label,options=[],value,change,placeholder=t('shared.searchAndSelect'),emptyPlaceholder,allowCustom=false,load,sourceKey='',total}: {
  label:string;options?:readonly DropdownOption[];value:string[];change:(value:string[])=>void;placeholder?:string;emptyPlaceholder?:string;
  allowCustom?:boolean;load?:LoadOptions;sourceKey?:string;total?:number
}) {
  const id=useId()
  const input=useRef<HTMLInputElement>(null)
  const root=useRef<HTMLDivElement>(null)
  const anchor=useRef<HTMLDivElement>(null)
  const [open,setOpen]=useState(false)
  const [query,setQuery]=useState('')
  const [index,setIndex]=useState(0)
  const term=query.trim()
  const remote=useDropdownOptions(open,term,sourceKey,load)
  const byValue=new Map(options.map(option=>[option.value,option.label]))
  const choices=load?remote.options:options.filter(option=>!value.includes(option.value) && option.label.toLowerCase().includes(term.toLowerCase()))
  const canAdd=allowCustom && term.length>0 && term.length<=255 && !value.includes(term) && !remote.busy &&
    !choices.some(option=>option.value===term)
  const items=canAdd?[...choices,{value:term,label:t('shared.add', { term })}]:[...choices]
  const active=Math.min(index,Math.max(0,items.length-1))
  const remaining=load?(term?total:remote.total??total):options.filter(option=>!value.includes(option.value)).length
  const hint=total!==undefined||options.length||value.length?t('shared.remaining', { count: (remaining??0) }):placeholder
  function select(option:DropdownOption) {
    change([...value,option.value])
    setQuery('')
    setIndex(0)
    input.current?.focus({preventScroll:true})
  }
  return <div ref={root} className="chip-select">
    <span id={id+'-label'} className="field-label">{label}</span>
    <div ref={anchor} className="chip-input">
      {value.map(item=><span className="input-chip" key={item}>
        {byValue.get(item)??item}<button type="button" aria-label={t('shared.remove', { label: (byValue.get(item)??item) })} onClick={()=>{
          change(value.filter(entry=>entry!==item))
          input.current?.focus({preventScroll:true})
        }}><X /></button>
      </span>)}
      <input ref={input} role="combobox" aria-labelledby={id+'-label'} aria-controls={id} aria-expanded={open}
        aria-autocomplete="list" aria-activedescendant={open&&items.length?id+'-'+active:undefined}
        value={query} maxLength={255} placeholder={!value.length && emptyPlaceholder ? emptyPlaceholder : hint} autoComplete="off"
        onFocus={()=>setOpen(true)} onChange={event=>{setQuery(event.target.value);setIndex(0);setOpen(true)}}
        onKeyDown={event=>{
          if(!open && ['ArrowDown','ArrowUp'].includes(event.key)){event.preventDefault();setOpen(true);return}
          if(open)dropdownKey(event,active,items.length,setIndex,index=>select(items[index]),()=>setOpen(false),remote.more)
          if(event.key==='Backspace' && !query && value.length)change(value.slice(0,-1))
        }} />
      <button type="button" className="chip-chevron" aria-label={open?t('shared.collapse', { label }):t('shared.expand', { label })} aria-expanded={open} onClick={()=>{
        if(open) setOpen(false)
        else {input.current?.focus({preventScroll:true});setOpen(true)}
      }}><ChevronDown /></button>
    </div>
    {open && <FloatingOptions anchor={anchor} root={root} close={()=>setOpen(false)} id={id+'-popup'} label={label}>
      <DropdownItems id={id} options={items} index={active} select={select} multiple
        loading={remote.busy} error={remote.error} more={remote.more} />
    </FloatingOptions>}
  </div>
}
