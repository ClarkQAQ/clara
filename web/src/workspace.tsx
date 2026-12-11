import { useEffect, useImperativeHandle, useLayoutEffect, useRef, useState, type Ref } from 'react'
import { Check, ChevronLeft, ChevronRight, File, Folder, FolderPlus, RotateCcw, Search, Zap } from 'lucide-react'
import { api } from './api'
import { Dialog } from './dialog'
import type { ComposerAttachment } from './home-composer-draft'
import { useKnowledgeCursor } from './knowledge-data'
import { libraryAttachment } from './library-nodes'
import { TooltipButton } from './tooltip'
import { ChevronDownIcon, SettingsSliderIcon } from './openai-icons'
import { modelReasoningLevels, type ModelChoice } from './reasoning'
import { SettingRow, SettingsGroup } from './settings-components'
import type { ListModelsResponse } from './rpc/cloud/v1/models_pb'

export { Dialog }

type Report = (reason:unknown) => void

const maxEffortParticles=[
  [5,44],[12,70],[19,27],[26,54],[33,37],[42,66],
  [48,23],[55,53],[63,71],[71,37],[79,61],[87,30],[94,55],
]

export type ModelPickerHandle = { open: () => void; close: () => void }

export function ModelPicker({ ref, catalog, choice, change, refresh, onTriggerOpen, iconOnly = false }: {
  ref?: Ref<ModelPickerHandle>;catalog?:ListModelsResponse;choice:ModelChoice;change:(choice:ModelChoice)=>Promise<void>;refresh:()=>void;onTriggerOpen?:()=>void;iconOnly?:boolean
}) {
  const [open,setOpen]=useState<'current'|'models'>()
  const [saving,setSaving]=useState(false)
  const anchor=useRef<HTMLDivElement>(null)
  const trigger=useRef<HTMLButtonElement>(null)
  const panel=useRef<HTMLDivElement>(null)
  const focusPanel=useRef(false)
  const alias=choice.alias || catalog?.defaultAlias || ''
  const model=catalog?.models.find(item=>item.alias===alias)
  const levels=modelReasoningLevels(model)
  const selected=levels.find(item=>item.level===choice.effort)
  const [draft,setDraft]=useState('')
  const current=levels.find(item=>item.level===draft)??selected
  const level=current?.level??''
  const step=current?levels.indexOf(current):0
  const last=levels.length-1
  const highest=levels[last]
  const highestLevel=highest?.level==='none' ? undefined : highest?.level
  const fill=!level?'0%':step===last?'100%':`calc(var(--effort-thumb-radius) + (100% - 2 * var(--effort-thumb-radius)) * ${step/last})`
  const label=current?.label??'默认强度'
  const title=model?.displayName||alias||'选择模型'
  const pending=useRef(false)
  function openPicker() {
    refresh()
    setOpen('current')
  }
  useImperativeHandle(ref, () => ({
    open() {
      focusPanel.current = true
      openPicker()
    },
    close: () => setOpen(undefined),
  }))
  useLayoutEffect(() => {
    if (!open || !focusPanel.current) return
    focusPanel.current = false
    panel.current?.focus({preventScroll: true})
  }, [open])
  useEffect(()=>{
    if(!open)return
    const outside=(event:PointerEvent)=>{if(!anchor.current?.contains(event.target as Node))setOpen(undefined)}
    const escape=(event:KeyboardEvent)=>{if(event.key==='Escape'){event.stopPropagation();setOpen(undefined);trigger.current?.focus()}}
    document.addEventListener('pointerdown',outside)
    document.addEventListener('keydown',escape)
    return ()=>{document.removeEventListener('pointerdown',outside);document.removeEventListener('keydown',escape)}
  },[open])
  async function select(next:ModelChoice,keepOpen=false) {
    if(pending.current)return
    pending.current=true
    setSaving(true)
    try {
      await change(next)
      if(!keepOpen){setOpen(undefined);trigger.current?.focus()}
    } catch {/* Caller reports the error. */}
    finally {
      pending.current=false
      setSaving(false)
      setDraft('')
    }
  }
  function commit(effort:string) {
    if(effort===choice.effort){setDraft('');return}
    setDraft(effort)
    void select({...choice,effort},true)
  }
  return <div className="model-anchor" ref={anchor}>
    <TooltipButton ref={trigger} className="model-trigger" data-icon-only={iconOnly || undefined} label="选择模型"
      tooltip={iconOnly ? title : '选择模型和推理强度'} tooltipDetail={iconOnly && selected ? selected.label : undefined} aria-expanded={!!open}
      onFocus={event => {if (open) event.preventDefault()}} onPointerEnter={event => {if (open) event.preventDefault()}}
      onClick={()=>{
        if (open) setOpen(undefined)
        else {
          onTriggerOpen?.()
          openPicker()
        }
      }}>
      {iconOnly ? <SettingsSliderIcon /> : <>
        <b>{title}</b>
        {selected && <span data-highest={selected.level===highestLevel}>{selected.label}</span>}
        <ChevronDownIcon />
      </>}
    </TooltipButton>
    {open==='current' && levels.length>0 && <div ref={panel} tabIndex={-1} className="model-popover effort-popover" role="group" aria-label="推理强度"
      data-level={level} data-highest={level===highestLevel}>
      <div className="effort-heading">
        <Zap className="effort-mark" aria-hidden="true" />
        <div className="effort-title">
          <strong>{label}</strong>
          <button type="button" className="effort-model" aria-label={'切换模型 '+title} onClick={()=>{setDraft('');setOpen('models')}}><span>{title}</span><ChevronRight /></button>
        </div>
        <TooltipButton className="icon effort-reset" label="恢复默认推理强度" disabled={saving || !choice.effort}
          onClick={()=>commit('')}><RotateCcw /></TooltipButton>
      </div>
      <div className="effort-track">
        <div className="effort-rail" aria-hidden="true">
          <div className="effort-fill" style={{width:fill}}>
            {level==='max' && <div className="effort-particles">{maxEffortParticles.map(([left,top])=><i key={left} style={{left:left+'%',top:top+'%'}} />)}</div>}
          </div>
        </div>
        <div className="effort-ticks" aria-hidden="true">{levels.map(item=><i key={item.level} />)}</div>
        <input aria-label="推理强度" aria-valuetext={label} type="range" min="0" max={last} step="1" value={step}
          aria-disabled={saving} onChange={event=>{if(!pending.current)setDraft(levels[Number(event.target.value)].level)}}
          onPointerUp={event=>{if(!pending.current)commit(levels[Number(event.currentTarget.value)].level)}}
          onPointerCancel={()=>setDraft('')}
          onKeyDown={event=>{
            const starting=!level && (event.key==='ArrowRight' || event.key==='ArrowUp')
            if (event.key==='Enter' || starting) {
              event.preventDefault()
              if(!pending.current)commit(levels[step].level)
            }
          }}
          onKeyUp={event=>{
            if(['ArrowLeft','ArrowRight','ArrowUp','ArrowDown','Home','End','PageUp','PageDown'].includes(event.key) && !pending.current)commit(levels[Number(event.currentTarget.value)].level)
          }}
          onBlur={()=>{if(draft && !pending.current)commit(draft)}} />
      </div>
    </div>}
    {(open==='models' || (open==='current' && !levels.length)) && <div ref={panel} tabIndex={-1} className="model-popover model-list" role="group" aria-label="模型目录">
      <p>选择模型</p>
      {catalog?.models.map(item=><button type="button" className="nav-row" key={item.alias} disabled={saving}
        aria-pressed={alias===item.alias}
        onClick={()=>void select({alias:item.alias,effort:alias===item.alias?choice.effort:''})}>
        <span>{item.displayName||item.alias}</span>{alias===item.alias && <Check aria-hidden="true" />}</button>)}
      {!catalog?.models.length && <p>暂无可用模型</p>}
    </div>}
  </div>
}

function parentPath(path: string) {
  return path.slice(0, path.lastIndexOf('/')) || '/'
}

export function FilePicker({ close, pick, root = '/', includeFolders = false }: {
  close: () => void; pick: (files: ComposerAttachment[]) => void; root?: string; includeFolders?: boolean
}) {
  const [path, setPath] = useState(root)
  const [term, setTerm] = useState('')
  const [selected, setSelected] = useState<Map<string, ComposerAttachment>>()
  const search = useRef<HTMLInputElement>(null)
  const {items, busy, error, refresh} = useKnowledgeCursor(JSON.stringify([path, term]), async (_cursor, signal) => {
    const result = await api.listFiles({path, term}, {signal})
    return {items: result.files, cursor: ''}
  })

  function submit(files: ComposerAttachment[]) {
    pick(files)
    close()
  }

  function choose(file: ComposerAttachment, multiple: boolean) {
    if (!selected && !multiple) return submit([file])
    setSelected(current => {
      const next = new Map(current)
      if (!next.delete(file.path)) next.set(file.path, file)
      return next
    })
  }

  function open(folder: string) {
    setPath(folder)
    setTerm('')
  }

  return <Dialog title={includeFolders ? '从项目文件夹添加' : '从资料库添加'} close={close}>
    <div className="picker-search"><Search aria-hidden="true" />
      <input ref={search} aria-label="搜索资料库" value={term} onChange={event => setTerm(event.target.value)} />
    </div>
    <div className="file-picker-path">
      <button type="button" className="icon" aria-label="上一级" disabled={path === root} onClick={() => setPath(parentPath(path))}>
        <ChevronLeft aria-hidden="true" />
      </button><span className="file-picker-name">{path}</span>
      {includeFolders && !selected && <button type="button" className="chip" onClick={() => setSelected(new Map())}>多选</button>}
    </div>
    <div className="file-picker-list">
      {busy && <p className="subtle" role="status">正在读取文件…</p>}
      {error && <div className="file-picker-error" role="status">
        {error}<button type="button" className="chip" onClick={() => void refresh()}>重试</button>
      </div>}
      {!busy && !error && !items.length && <p className="subtle">没有匹配的文件</p>}
      {items.map(file => {
        const parent = parentPath(file.path)
        const name = file.path.split('/').at(-1) || file.path
        const selectableFolder = includeFolders && file.directory && !!file.entryId
        const attachment = selectableFolder
          ? libraryAttachment({id: file.entryId, path: file.path, name, kind: 'folder'})
          : {path: file.path, name}
        const browse = file.directory && !(selectableFolder && selected)
        const checked = !browse && selected?.has(attachment.path)
        return <div className="library-picker-row" key={file.path}>
          <button type="button" className="nav-row" aria-pressed={browse ? undefined : checked}
            onClick={event => browse ? open(file.path) : choose(attachment, event.ctrlKey || event.metaKey)}>
            {file.directory ? <Folder aria-hidden="true" /> : <File aria-hidden="true" />}
            <span className="file-picker-name">
              {name}
              {parent !== path && <small>{parent}</small>}
            </span>
            {browse && includeFolders ? <ChevronRight aria-hidden="true" /> : checked && <Check size={18} aria-hidden="true" />}
          </button>
          {selectableFolder && (selected
            ? <TooltipButton className="icon" label={'浏览子项 ' + name} onClick={() => open(file.path)}><ChevronRight aria-hidden="true" /></TooltipButton>
            : <TooltipButton className="icon" label={'添加文件夹 ' + name} onClick={event => choose(attachment, event.ctrlKey || event.metaKey)}><FolderPlus aria-hidden="true" /></TooltipButton>)}
        </div>
      })}
    </div>
    {selected && <div className="dialog-actions file-picker-selection">
      <span role="status">已选择 {selected.size} {includeFolders ? '项' : '个文件'}</span>
      <button type="button" className="chip" onClick={() => {
        setSelected(undefined)
        search.current?.focus()
      }}>取消多选</button>
      <button type="button" className="primary" disabled={!selected.size} onClick={() => submit([...selected.values()])}>添加</button>
    </div>}
  </Dialog>
}

export { Appearance } from './appearance'

export function formatBytes(value:bigint) {
  const size=Number(value)
  if(size<1024)return size+' B'
  if(size<1024**2)return (size/1024).toFixed(1)+' KB'
  if(size<1024**3)return (size/1024**2).toFixed(1)+' MB'
  return (size/1024**3).toFixed(1)+' GB'
}

export function Storage({ openFiles,report }: {openFiles:()=>void;report:Report}) {
  const [usage,setUsage]=useState<{storageBytes:bigint;storageQuota:bigint}>()
  useEffect(()=>{void api.getUsage({}).then(setUsage).catch(report)},[])
  return <div className="storage-content">
    <SettingsGroup title="存储用量">
      <SettingRow label="已使用">
        <span className="storage-amount">{usage ? formatBytes(usage.storageBytes) : '—'}</span>
      </SettingRow>
      <SettingRow label="存储配额">
        <span className="storage-amount">{usage ? usage.storageQuota ? formatBytes(usage.storageQuota) : '不限' : '—'}</span>
      </SettingRow>
      {!!usage?.storageQuota && <progress aria-label="存储使用率"
        value={Number(usage.storageBytes > usage.storageQuota ? usage.storageQuota : usage.storageBytes)} max={Number(usage.storageQuota)} />}
      <SettingRow label="文件">
        <button type="button" className="chip" aria-label="打开文件" onClick={openFiles}>打开</button>
      </SettingRow>
    </SettingsGroup>
  </div>
}
