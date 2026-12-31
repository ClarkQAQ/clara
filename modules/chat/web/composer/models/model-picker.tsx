import { t } from '../../../../../web/src/shared/i18n'
import { useEffect, useImperativeHandle, useLayoutEffect, useRef, useState, type CSSProperties, type PointerEvent, type Ref } from 'react'
import { Check, ChevronRight, Infinity as InfinityIcon, RotateCcw, Zap } from 'lucide-react'
import { ChevronDownIcon, SettingsSliderIcon } from '../../../../../web/src/shared/ui/openai-icons'
import { pickerLevels, type ModelChoice, type RuntimeMode, type RuntimeModes } from './reasoning'
import type { ListModelsResponse } from '../../../../../web/src/rpc/cloud/v1/models_pb'
import { TooltipButton } from '../../../../../web/src/shared/ui/tooltip'
import './model-picker.css'

export type ModelPickerHandle = {open: () => void; close: () => void}
type Step = {level: string; label: string}
type Drag = {pointer: number; left: number; width: number; value: string; end: boolean; hold?: number}

const swarmSparks = Array.from({length: 14}, (_, i) => <i key={i} style={{
  left: (5 + i * 37 % 85) + '%',
  top: (24 + i * 19 % 49) + '%',
  animationDelay: -i * .57 + 's',
}} />)

const persistentStars = Array.from({length: 36}, (_, i) => <i key={i} style={{
  left: (6 + i * 2.35 + i % 3) + '%',
  top: (16 + i * (37 + i) % 61) + '%',
  animationDelay: -i * .21 + 's',
  animationDuration: (3.6 + i % 5 * .42) + 's',
}} />)

function EffortSlider({steps, value, modes, effort, commit, preview}: {
  steps: Step[]; value: string; modes: RuntimeModes; effort: string
  commit: (level: string) => void; preview: (level?: string) => void
}) {
  const drag = useRef<Drag | undefined>(undefined)
  const slider = useRef<HTMLDivElement>(null)
  const [holding, setHolding] = useState(false)
  const [dragging, setDragging] = useState(false)
  const [position, setPosition] = useState<number>()
  const persistent = value === 'persistent'
  const togglePersistent = () => commit(persistent ? (modes.swarm ? 'swarm' : effort) : 'persistent')
  const last = steps.length - 1
  const railEnd = modes.persistent ? last - 1 : last
  const index = Math.max(0, steps.findIndex(item => item.level === value))
  const ratio = position ?? (persistent ? 1 : railEnd ? index / railEnd : 0)

  useEffect(() => () => window.clearTimeout(drag.current?.hold), [])

  function move(event: PointerEvent<HTMLDivElement>) {
    const current = drag.current
    if (!current || current.pointer !== event.pointerId) return
    const x = event.clientX - current.left
    if (modes.persistent && x > current.width + 5) {
      if (current.end || current.hold !== undefined || current.value === 'persistent') return
      setPosition(1)
      current.value = steps[railEnd].level
      preview(current.value)
      setHolding(true)
      current.hold = window.setTimeout(() => {
        current.value = 'persistent'
        setHolding(false)
        preview('persistent')
      }, 1000)
      return
    }
    window.clearTimeout(current.hold)
    current.hold = undefined
    current.end = false
    setHolding(false)
    const fraction = Math.max(0, Math.min(1, (x - 14) / (current.width - 28)))
    if (event.type==='pointermove' && railEnd) setPosition(fraction)
    current.value = steps[Math.round(fraction * railEnd)].level
    preview(current.value)
  }

  function finish(event: PointerEvent<HTMLDivElement>, cancel = false) {
    const current = drag.current
    if (!current || current.pointer !== event.pointerId) return
    window.clearTimeout(current.hold)
    drag.current = undefined
    setPosition(undefined)
    setDragging(false)
    setHolding(false)
    if (cancel) preview()
    else if (current.end) togglePersistent()
    else commit(current.value)
  }

  return <div className="effort-track" data-persistent={persistent} data-has-persistent={modes.persistent}
    data-dragging={dragging} data-follow={position!==undefined && !persistent && !holding} data-holding={holding}
    style={{'--position':ratio} as CSSProperties}
    onPointerDown={event => {
      if (!event.isPrimary || event.button !== 0 || !slider.current || drag.current) return
      event.preventDefault()
      const {left, width} = slider.current.getBoundingClientRect()
      event.currentTarget.setPointerCapture(event.pointerId)
      const end = modes.persistent && event.clientX > left + width + 5
      drag.current = {pointer:event.pointerId, left, width, value, end}
      setDragging(true)
      if (!end) move(event)
    }}
    onPointerMove={move} onPointerUp={event => finish(event)}
    onPointerCancel={event => finish(event,true)} onLostPointerCapture={event => finish(event,true)}>
    <div ref={slider} tabIndex={0} role="slider" className="effort-scale" aria-label={t('chat.model.effort')}
      aria-valuemin={0} aria-valuemax={last} aria-valuenow={index} aria-valuetext={value ? steps[index].label : t('chat.model.default')}
      onKeyDown={event => {
        let next = index
        switch (event.key) {
          case 'Home': case 'PageDown': next = 0; break
          case 'End': case 'PageUp': next = last; break
          case 'ArrowLeft': case 'ArrowDown': next = Math.max(0, index-1); break
          case 'ArrowRight': case 'ArrowUp': next = value || steps[0].level==='' ? Math.min(last, index+1) : 0; break
          case 'Enter': case ' ': break
          default: return
        }
        event.preventDefault()
        commit(steps[next].level)
      }}>
      <div className="effort-rail" aria-hidden="true">
        <div className="effort-fill">
          {modes.swarm && <div className="effort-swarm">{swarmSparks}</div>}
          {modes.persistent && <div className="effort-persistent"><div className="effort-stars">{persistentStars}</div></div>}
        </div>
        <div className="effort-ticks">{steps.slice(0, railEnd + 1).map(item=><i key={item.level} />)}</div>
      </div>
      <span className="effort-thumb" aria-hidden="true" />
    </div>
    {modes.persistent && <button type="button" className="effort-infinity" aria-label={t('chat.model.persistentMode')} aria-pressed={persistent}
      onClick={event => {if (event.detail === 0) togglePersistent()}}><InfinityIcon /></button>}
  </div>
}

export function ModelPicker({ref,catalog,choice,change,refresh,onTriggerOpen,iconOnly=false,modes}: {
  ref?: Ref<ModelPickerHandle>; catalog?: ListModelsResponse; choice: ModelChoice; change: (choice:ModelChoice)=>Promise<void>
  refresh: () => void; onTriggerOpen?: () => void; iconOnly?: boolean; modes: RuntimeModes
}) {
  const [open,setOpen] = useState<'current'|'models'>()
  const [draft,setDraft] = useState<string>()
  const anchor = useRef<HTMLDivElement>(null)
  const trigger = useRef<HTMLButtonElement>(null)
  const panel = useRef<HTMLDivElement>(null)
  const focusPanel = useRef(false)
  const alias = choice.alias || catalog?.defaultAlias || ''
  const model = catalog?.models.find(item=>item.alias===alias)
  const levels = pickerLevels(model, modes)
  const selected = choice.runtimeMode || choice.effort
  const value = draft ?? selected
  const label = (level:string) => levels.find(item=>item.level===level)?.label
  const title = model?.displayName || alias || t('chat.composer.selectModel')

  function close() { setOpen(undefined); setDraft(undefined) }
  function show() { refresh(); setOpen('current') }
  useImperativeHandle(ref, () => ({
    open() {focusPanel.current = true; show()}, close,
  }))
  useLayoutEffect(() => {
    if (!open || !focusPanel.current) return
    focusPanel.current = false
    panel.current?.focus({preventScroll:true})
  }, [open])
  useEffect(()=>{
    if (!open) return
    const outside = (event:globalThis.PointerEvent) => {if (!anchor.current?.contains(event.target as Node)) close()}
    const escape = (event:KeyboardEvent) => {if (event.key==='Escape') {event.stopPropagation(); close(); trigger.current?.focus()}}
    document.addEventListener('pointerdown',outside)
    document.addEventListener('keydown',escape)
    return () => {document.removeEventListener('pointerdown',outside); document.removeEventListener('keydown',escape)}
  },[open])

  function commit(level:string) {
    setDraft(undefined)
    if (level===selected) return
    const runtimeMode: RuntimeMode = level==='swarm' || level==='persistent' ? level : ''
    void change({...choice,runtimeMode,effort:runtimeMode ? choice.effort : level}).catch(()=>{})
  }
  return <div className="model-anchor" ref={anchor} data-mode={choice.runtimeMode}>
    <TooltipButton ref={trigger} className="model-trigger" data-icon-only={iconOnly || undefined} label={t('chat.composer.selectModel')}
      tooltip={iconOnly ? title : t('chat.model.choose')} tooltipDetail={iconOnly ? label(selected) : undefined} aria-expanded={!!open}
      onFocus={event=>{if(open)event.preventDefault()}} onPointerEnter={event=>{if(open)event.preventDefault()}}
      onClick={()=>{if(open) close(); else {onTriggerOpen?.(); show()}}}>
      {iconOnly ? <SettingsSliderIcon /> : <>
        <b>{title}</b>
        {selected && <span>{label(selected)}</span>}
        <ChevronDownIcon />
      </>}
    </TooltipButton>
    {open==='current' && levels.length>0 && <div ref={panel} tabIndex={-1} className="model-popover effort-popover" role="group" aria-label={t('chat.model.effort')}
      data-level={value} data-special={value==='swarm'||value==='persistent'}>
      <div className="effort-heading">
        <Zap className="effort-mark" aria-hidden="true" />
        <button type="button" className="effort-title" aria-label={t('chat.model.switch', { title })}
          onClick={()=>{focusPanel.current = true; setOpen('models')}}>
          <strong>{label(value) || t('chat.model.default')}</strong>
          <span className="effort-model"><span>{title}</span><ChevronRight /></span>
          {modes.persistent && <span className="effort-hold-hint">{t('chat.model.hold')}</span>}
        </button>
        <TooltipButton className="icon effort-reset" label={t('chat.model.reset')} disabled={!selected}
          onClick={()=>commit('')}><RotateCcw /></TooltipButton>
      </div>
      <EffortSlider steps={levels} value={value} modes={modes} effort={choice.effort} preview={setDraft} commit={commit} />
    </div>}
    {(open==='models' || (open==='current' && !levels.length)) && <div ref={panel} tabIndex={-1} className="model-popover model-list" role="group" aria-label={t('chat.model.catalog')}>
      <p>{t('chat.composer.selectModel')}</p>
      {catalog?.models.map(item=><button type="button" className="nav-row" key={item.alias} aria-pressed={alias===item.alias}
        onClick={()=>{
          close()
          trigger.current?.focus()
          void change({...choice,alias:item.alias,effort:alias===item.alias ? choice.effort : ''}).catch(()=>{})
        }}>
        <span>{item.displayName||item.alias}</span>{alias===item.alias && <Check aria-hidden="true" />}</button>)}
      {!catalog?.models.length && <p>{t('chat.model.empty')}</p>}
    </div>}
  </div>
}
