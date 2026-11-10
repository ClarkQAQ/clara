import { useEffect, useRef, useState, type ReactNode } from 'react'
import { ArrowUpRight, Check, ChevronDown, ChevronLeft, ChevronRight, Clock3, File, Folder, Plus, RotateCcw, Search, X, Zap } from 'lucide-react'
import { api } from './api'
import { modelReasoningLevels, type ModelChoice } from './reasoning'
import type { Automation } from './rpc/clara/v1/integrations_pb'
import type { File as CloudFile } from './rpc/clara/v1/workspace_pb'
import type { ListModelsResponse } from './rpc/clara/v1/models_pb'

type Report = (reason:unknown) => void

export function Dialog({ title, close, children, className='' }: {title:string;close:()=>void;children:ReactNode;className?:string}) {
  const ref=useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const dialog=ref.current
    dialog?.showModal()
    return () => dialog?.close()
  },[])
  return <dialog ref={ref} aria-label={title} className={'work-dialog '+className}
    onCancel={event=>{event.preventDefault();close()}}
    onClick={event=>{if(event.target===event.currentTarget)close()}}>
    <div className="dialog-content">
      <header><h2>{title}</h2><button type="button" className="icon" aria-label="关闭" onClick={close}><X /></button></header>
      {children}
    </div>
  </dialog>
}

const maxEffortParticles=[
  [5,44],[12,70],[19,27],[26,54],[33,37],[42,66],
  [48,23],[55,53],[63,71],[71,37],[79,61],[87,30],[94,55],
]

export function ModelPicker({ catalog, choice, change, refresh }: {
  catalog?:ListModelsResponse;choice:ModelChoice;change:(choice:ModelChoice)=>Promise<void>;refresh:()=>void
}) {
  const [open,setOpen]=useState<'current'|'models'>()
  const [saving,setSaving]=useState(false)
  const anchor=useRef<HTMLDivElement>(null)
  const trigger=useRef<HTMLButtonElement>(null)
  const alias=choice.alias || catalog?.defaultAlias || ''
  const model=catalog?.models.find(item=>item.alias===alias)
  const levels=modelReasoningLevels(model)
  const selected=levels.find(item=>item.level===choice.effort)
  const [draft,setDraft]=useState('')
  const current=levels.find(item=>item.level===draft)??selected
  const level=current?.level??''
  const step=current?levels.indexOf(current):0
  const last=levels.length-1
  const fill=!level?'0%':step===last?'100%':`calc(var(--effort-thumb-radius) + (100% - 2 * var(--effort-thumb-radius)) * ${step/last})`
  const label=current?.label??'默认强度'
  const title=model?.displayName||alias||'选择模型'
  const pending=useRef(false)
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
    <button ref={trigger} type="button" className="model-trigger" aria-label="选择模型" aria-expanded={!!open} onClick={()=>{
      if(!open)refresh()
      setOpen(open ? undefined : 'current')
    }}><b>{title}</b>{selected && <span>{selected.label}</span>}<ChevronDown /></button>
    {open==='current' && levels.length>0 && <div className="model-popover effort-popover" role="group" aria-label="推理强度" data-level={level}>
      <div className="effort-heading">
        <Zap className="effort-mark" aria-hidden="true" />
        <div className="effort-title">
          <strong>{label}</strong>
          <button type="button" className="effort-model" aria-label={'切换模型 '+title} onClick={()=>{setDraft('');setOpen('models')}}><span>{title}</span><ChevronRight /></button>
        </div>
        <button className="icon effort-reset" type="button" aria-label="恢复默认推理强度" disabled={saving || !choice.effort}
          onClick={()=>commit('')}><RotateCcw /></button>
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
      <div className="effort-levels">
        {levels.map(item=><button type="button" key={item.level} title={item.label} aria-pressed={level===item.level} disabled={saving}
          onClick={()=>commit(item.level)}>{item.label}</button>)}
      </div>
    </div>}
    {(open==='models' || (open==='current' && !levels.length)) && <div className="model-popover model-list" role="group" aria-label="模型目录">
      <p>选择模型</p>
      {catalog?.defaultAlias && <button type="button" className="nav-row" disabled={saving} onClick={()=>void select(choice.alias?{alias:'',effort:''}:choice)}>
        <span>默认<small>{catalog.defaultAlias}</small></span>{!choice.alias && <Check />}</button>}
      {catalog?.models.map(item=><button type="button" className="nav-row" key={item.alias} disabled={saving} onClick={()=>void select(choice.alias===item.alias?choice:{alias:item.alias,effort:''})}>
        <span>{item.displayName||item.alias}{item.displayName && item.displayName!==item.alias && <small>{item.alias}</small>}</span>{choice.alias===item.alias && <Check />}</button>)}
      {!catalog?.models.length && <p>暂无可用模型</p>}
      {levels.length>0 && <button type="button" className="nav-row" onClick={()=>setOpen('current')}><Zap />推理强度<ChevronRight /></button>}
    </div>}
  </div>
}

export function FilePicker({ close, pick, report }: {close:()=>void;pick:(file:CloudFile)=>void;report:Report}) {
  const [path,setPath]=useState('/')
  const [term,setTerm]=useState('')
  const [files,setFiles]=useState<CloudFile[]>([])
  useEffect(()=>{
    const controller=new AbortController()
    void api.listFiles({path,term},{signal:controller.signal}).then(value=>setFiles(value.files)).catch(reason=>{if(!controller.signal.aborted)report(reason)})
    return ()=>controller.abort()
  },[path,term])
  return <Dialog title="从资料空间添加" close={close}>
    <div className="picker-search"><Search /><input aria-label="搜索资料空间" value={term} onChange={event=>setTerm(event.target.value)} /></div>
    <div className="file-picker-path"><button type="button" className="icon" aria-label="上一级" disabled={path==='/'} onClick={()=>setPath(path.slice(0,path.lastIndexOf('/')) || '/')}><ChevronLeft /></button>{path}</div>
    <div className="file-picker-list">
      {!files.length && <p className="subtle">没有匹配的文件</p>}
      {files.map(file=><button type="button" className="nav-row" key={file.path} onClick={()=>{
        if(file.directory){setPath(file.path);setTerm('');return}
        pick(file);close()
      }}>{file.directory?<Folder />:<File />}{file.path.split('/').at(-1)}</button>)}
    </div>
  </Dialog>
}

export function useAutomations(enabled:boolean,report:Report) {
  const [items,setItems]=useState<Automation[]>([])
  async function refresh(){setItems((await api.listAutomations({})).automations)}
  useEffect(()=>{if(enabled)void refresh().catch(report)},[enabled])
  return {items,refresh}
}

type TaskDraft={title:string;expression:string;prompt:string;id?:string;enabled?:boolean}
const presets=[
  ['📝','每日简报','每天汇总我关注的事项和待跟进的工作。','0 9 * * *'],
  ['📌','检查待办','检查尚未完成的任务，列出下一步和需要我确认的问题。','0 9 * * 1-5'],
  ['📁','整理文件','查看资料空间的近期文件，列出需要归类的文件。','0 16 * * 5'],
  ['📚','每周回顾','整理本周已完成的工作、未解决的问题和下周计划。','0 16 * * 5'],
  ['🕒','进度检查','回顾最近的 Agent 会话，汇总工作进度和阻塞。','0 12 * * 1-5'],
  ['📅','准备下周','根据近期任务给出下周的工作安排建议。','0 17 * * 0'],
]
export function SchedulePage({ item, draft, edit, close, pick, refresh, report }: {
  item?:Automation;draft?:TaskDraft;edit:(value:TaskDraft)=>void;close:()=>void;pick:(id:string)=>void;refresh:()=>Promise<void>;report:Report
}) {
  const [saving,setSaving]=useState(false)
  return <section className="schedule-page">
    {item ? <div className="schedule-detail">
      <span className="schedule-clock"><Clock3 /></span><h1>{item.title}</h1>
      <div className="setting-group">
        <div className="setting-row"><span>任务内容</span><p>{item.prompt}</p></div>
        <div className="setting-row"><span>运行时间</span><code>{item.expression}</code></div>
        <div className="setting-row"><span>下次执行</span><span>{item.enabled ? new Date(Number(item.nextAt)).toLocaleString() : '已暂停'}</span></div>
      </div>
      <div className="inline schedule-actions">
        <button className="chip" onClick={()=>edit(item)}>编辑任务</button>
        <button className="chip" onClick={()=>void api.putAutomation({automation:{...item,enabled:!item.enabled}}).then(refresh).catch(report)}>{item.enabled?'暂停':'启用'}</button>
        <button className="plain danger" onClick={()=>{if(confirm('删除这项定时任务？'))void api.deleteAutomation({id:item.id}).then(refresh).then(()=>pick('')).catch(report)}}>删除</button>
      </div>
    </div> : <div className="schedule-empty">
      <span className="schedule-clock"><Clock3 /></span><h1>安排任务</h1><p>让 Clara 定期跟进工作，到时间自动执行。</p>
      <div className="schedule-presets">{presets.map(([icon,title,prompt,expression])=><button key={title} onClick={()=>edit({title,prompt,expression})}>
        <span aria-hidden="true">{icon}</span><div><strong>{title}</strong><small>{prompt}</small></div><ArrowUpRight className="preset-arrow" />
      </button>)}</div>
      <button className="chip schedule-new" onClick={()=>edit({title:'',prompt:'',expression:''})}><Plus />新建任务</button>
    </div>}
    {draft && <Dialog title={draft.id?'编辑任务':'新建任务'} close={close}>
      <form className="work-form" onSubmit={event=>{
        event.preventDefault()
        const form=new FormData(event.currentTarget)
        setSaving(true)
        void api.putAutomation({automation:{id:draft.id,title:String(form.get('title')),expression:String(form.get('expression')),prompt:String(form.get('prompt')),enabled:draft.enabled??true}})
          .then(async result=>{await refresh();if(result.automation)pick(result.automation.id);close()}).catch(report).finally(()=>setSaving(false))
      }}>
        <label>名称<input name="title" required defaultValue={draft.title} /></label>
        <label>任务内容<textarea name="prompt" required defaultValue={draft.prompt} rows={4} /></label>
        <label>Cron 表达式（默认 UTC）<input name="expression" required defaultValue={draft.expression} placeholder="0 9 * * 1-5" /></label>
        <button className="primary" disabled={saving}>保存任务</button>
      </form>
    </Dialog>}
  </section>
}

export const palette=[['gray','银灰'],['blue','天蓝'],['yellow','金黄'],['pink','桃粉'],['lime','青柠'],['purple','紫色']]
export function Appearance() {
  const [theme,setTheme]=useState(()=>localStorage.getItem('clara.theme') || 'dark')
  const [accent,setAccent]=useState(()=>localStorage.getItem('clara.accent') || 'pink')
  return <><h2>视觉风格</h2>
    <div className="setting-group"><div className="setting-row"><span>模式</span><div className="theme-choices">
      {[['system','系统'],['light','浅色'],['dark','深色']].map(([value,label])=><button type="button" key={value} className="theme-choice" data-sample={value}
        aria-pressed={theme===value} onClick={()=>{setTheme(value);localStorage.setItem('clara.theme',value);document.documentElement.dataset.theme=value}}><i />{label}</button>)}
    </div></div></div>
    <div className="setting-group appearance-accent"><label className="setting-row"><span>强调色</span>
      <select value={accent} onChange={event=>{const value=event.target.value;setAccent(value);localStorage.setItem('clara.accent',value);document.documentElement.dataset.accent=value}}>
        {palette.map(([value,label])=><option key={value} value={value}>{label}</option>)}
      </select></label></div>
  </>
}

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
    {usage && <><strong>已使用 {formatBytes(usage.storageBytes)}{usage.storageQuota ? '，共 '+formatBytes(usage.storageQuota) : ' · 无配额限制'}</strong>
      {!!usage.storageQuota && <progress aria-label="存储使用率" value={Math.min(Number(usage.storageBytes),Number(usage.storageQuota))} max={Number(usage.storageQuota)} />}</>}
    <h2>管理存储空间</h2><p className="subtle">浏览和整理账号中的文件。</p>
    <div className="setting-group"><button type="button" className="setting-row storage-link" onClick={openFiles}>文件<ChevronRight /></button></div>
  </div>
}
