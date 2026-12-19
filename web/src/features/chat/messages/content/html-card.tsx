import { useContext, useEffect, useEffectEvent, useId, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { CodeXml, Download, FileCode2, Layers, Maximize2, Monitor, Play, RotateCw, X } from 'lucide-react'
import { Action, CopyAction } from '../message-action'
import { canvasPanel, usePanelResize } from '../../../../shared/ui/panel-resize'
import { usePreferences } from '../../../../shared/preferences/preferences-context'
import { ReplyControls } from '../reply-controls'
import { TooltipButton } from '../../../../shared/ui/tooltip'
import './html-card.css'

type Report = (error: unknown) => void

export function SourceFallback({source, report, children}: {source: string; report: Report; children: ReactNode}) {
  return <div className="reply-source-fallback">
    <CopyAction text={source} label="复制源码" report={report} />
    {children}
  </div>
}

function CodeStream({source}: {source: string}) {
  const lines = source.trimEnd().split('\n')
  const start = Math.max(0, lines.length - 22)
  return <div className="html-stream" aria-hidden="true">
    <code>{lines.slice(start).map((line, i) =>
      <span key={start + i}><small>{start + i + 1}</small>{line}</span>
    )}</code>
  </div>
}

export function GeneratingCard({source, title, ui}: {source: string; title?: string; ui: boolean}) {
  return <section className="html-card html-generating">
    <header>
      {ui ? <Layers /> : <FileCode2 />}
      <span className="html-title">{title || (ui ? '交互组件' : 'HTML')}</span>
      <span role="status">正在生成</span>
    </header>
    {ui ? <div className="ui-skeleton" aria-hidden="true"><i /><i /><i /></div> : <CodeStream source={source} />}
  </section>
}

export function highlightedHTML(source: string, highlight: typeof import('../../../documents/editor/markdown-highlight').highlight) {
  const parts: ReactNode[] = []
  let cursor = 0
  for (const {from, to, style} of highlight('xml', source)) {
    if (cursor < from) parts.push(source.slice(cursor, from))
    parts.push(<span key={from} className={style}>{source.slice(from, to)}</span>)
    cursor = to
  }
  parts.push(source.slice(cursor))
  return parts
}

function Source({source}: {source: string}) {
  const [syntax, setSyntax] = useState<typeof import('../../../documents/editor/markdown-highlight')>()
  useEffect(() => { void import('../../../documents/editor/markdown-highlight').then(setSyntax).catch(() => {}) }, [])
  const code = useMemo(() => syntax ? highlightedHTML(source, syntax.highlight) : source, [syntax, source])
  return <pre className="html-source" tabIndex={0}><code>{code}</code></pre>
}

export function HTMLLoading() {
  return <div className="html-loading" role="status">正在加载…</div>
}

function PreviewFrame({source, title, close, live}: {
  source: string; title: string; close: () => void; live: boolean
}) {
  const frame = useRef<HTMLIFrameElement>(null)
  const {reducedMotion} = usePreferences()
  const [loaded, setLoaded] = useState(false)
  const [reveal, setReveal] = useState(false)
  const [error, setError] = useState('')
  const escape = useEffectEvent(close)
  useLayoutEffect(() => {
    const node = frame.current!
    let sent = false
    let timer: number
    function receive(event: MessageEvent) {
      if (event.source !== node.contentWindow) return
      const data = event.data
      switch (data?.type) {
        case 'clara-preview-ready':
          if (sent) return
          sent = true
          node.contentWindow?.postMessage({type: 'clara-preview-render', html: source}, '*')
          break
        case 'clara-preview-loaded':
          window.clearTimeout(timer)
          setError('')
          setLoaded(true)
          setReveal(live)
          break
        case 'clara-preview-error':
          window.clearTimeout(timer)
          setError(typeof data.message === 'string' && data.message || '页面运行失败')
          break
        case 'clara-preview-escape':
          escape()
      }
    }
    const observer = new IntersectionObserver(entries => {
      if (!entries.some(entry => entry.isIntersecting)) return
      observer.disconnect()
      window.addEventListener('message', receive)
      timer = window.setTimeout(() => setError('预览加载超时，请重新运行'), 15000)
      node.src = '/api/html-preview'
    }, {rootMargin: '180px'})
    observer.observe(node)
    return () => {
      observer.disconnect()
      window.clearTimeout(timer)
      window.removeEventListener('message', receive)
    }
  }, [source])
  useEffect(() => {
    if (!reveal) return
    const timer = window.setTimeout(() => setReveal(false), 450)
    return () => window.clearTimeout(timer)
  }, [reveal])

  const revealing = reveal && !reducedMotion && !error
  return <div className="html-preview" data-reveal={revealing || undefined}>
    <iframe ref={frame} title={title} sandbox="allow-scripts" />
    {(!loaded && !error || revealing) && (live ? <CodeStream source={source} /> : <HTMLLoading />)}
    {error && <div role="alert">{error}</div>}
  </div>
}

function download(source: string, title: string) {
  const url = URL.createObjectURL(new Blob([source], {type: 'text/html;charset=utf-8'}))
  const link = document.createElement('a')
  link.href = url
  link.download = /\.html?$/i.test(title) ? title : title + '.html'
  link.click()
  window.setTimeout(() => URL.revokeObjectURL(url), 1000)
}

type HTMLView = {title: string; close: () => void; report: Report}

function HTMLViewer({source, title, close, report, manual, live, toolbar, heading, downloadAction, toggle, status}: HTMLView & {
  source?: string; status?: ReactNode
  manual?: boolean; live?: boolean; toolbar?: HTMLElement | null
  heading?: ReactNode; downloadAction?: ReactNode; toggle?: ReactNode
}) {
  const [code, setCode] = useState(!!manual)
  const [run, setRun] = useState(manual ? 0 : 1)
  const actions = source === undefined ? downloadAction : <>
    {run > 0 && <div className="html-switch">
      <TooltipButton label="预览" aria-pressed={!code} onClick={() => setCode(false)}><Monitor /><span>预览</span></TooltipButton>
      <TooltipButton label="代码" aria-pressed={code} onClick={() => setCode(true)}><CodeXml /><span>代码</span></TooltipButton>
    </div>}
    <CopyAction text={source} label="复制 HTML" report={report} />
    {downloadAction}
    {run > 0 ? <Action label="重新运行" onClick={() => {setCode(false); setRun(run + 1)}}><RotateCw /></Action>
      : <button className="html-run" onClick={() => {setCode(false); setRun(1)}}><Play />运行</button>}
  </>
  return <>
    {toolbar === undefined ? <header>{heading}{actions}{toggle}</header> :
      toolbar && createPortal(<div className="html-file-actions">{actions}</div>, toolbar)}
    {source === undefined && <div className="html-file-status">{status ?? <HTMLLoading />}</div>}
    {source !== undefined && code && <Source source={source} />}
    {source !== undefined && run > 0 && <div hidden={code} className="html-output">
      <PreviewFrame key={run} source={source} title={title} live={!!live && !manual && run === 1} close={close} />
    </div>}
  </>
}

export function HTMLFileViewer(props: HTMLView & {source: string; toolbar: HTMLElement | null}) {
  return <div className="html-file-viewer"><HTMLViewer {...props} /></div>
}

function CanvasResize({main, available, controls}: {main: HTMLElement; available: number; controls: string}) {
  const {width, handle} = usePanelResize(canvasPanel(available))
  useLayoutEffect(() => {
    main.style.setProperty('--html-panel-width', width + 'px')
  }, [main, width])

  return <div className="panel-resize html-resize" aria-label="调整画布宽度" aria-controls={controls} {...handle} />
}

export function HTMLCard({source, title, manual, live, report, attachment, status}: {
  source?: string; title?: string; manual?: boolean; live?: boolean; report: Report
  attachment?: {id: string; open: () => void; download: ReactNode}; status?: ReactNode
}) {
  const controls = useContext(ReplyControls)!
  const id = useId()
  const canvasId = attachment?.id ?? id
  const expanded = controls.expanded === canvasId
  const [split, setSplit] = useState<{main: HTMLElement; available: number}>()
  const name = title || /<title\b[^>]*>([^<]+)<\/title>/i.exec(source ?? '')?.[1].trim() || 'HTML'
  const panel = useRef<HTMLDialogElement>(null)
  const toggle = useRef<HTMLButtonElement>(null)

  function close() {
    if (!expanded) return
    controls.expand()
    toggle.current?.focus({preventScroll: true})
  }

  // Keep the same iframe mounted while switching between the timeline,
  // a non-modal desktop pane and a full-screen mobile dialog.
  useLayoutEffect(() => {
    if (!expanded) return
    const dialog = panel.current!
    const main = dialog.closest<HTMLElement>('.main')!
    function reset() {
      if (dialog.open) dialog.close()
      if (dialog.matches(':popover-open')) dialog.hidePopover()
      dialog.removeAttribute('popover')
      main.style.removeProperty('--html-panel-width')
      setSplit(undefined)
    }
    function resize() {
      const width = main.getBoundingClientRect().width
      if (width < 860) {
        if (dialog.open) return
        reset()
        dialog.showModal()
      } else {
        if (dialog.open) reset()
        setSplit({main, available: width})
        if (dialog.matches(':popover-open')) return
        dialog.popover = 'manual'
        dialog.showPopover()
      }
      toggle.current?.focus({preventScroll: true})
    }
    function key(event: KeyboardEvent) {
      if (event.key !== 'Escape' || event.defaultPrevented || event.isComposing) return
      if (document.querySelector('dialog:modal, [role="menu"], .model-popover, .composer[data-actions-open="true"]')) return
      event.preventDefault()
      close()
    }
    const observer = new ResizeObserver(resize)
    observer.observe(main, {box: 'border-box'})
    resize()
    window.addEventListener('keydown', key)
    return () => {
      observer.disconnect()
      window.removeEventListener('keydown', key)
      reset()
    }
  }, [expanded])

  const heading = <>
    <FileCode2 />
    {attachment ? <button type="button" className="html-title" title={name} aria-label={'打开文件 ' + name}
      onClick={attachment.open}>{name}</button> : <span className="html-title" title={name}>{name}</span>}
  </>
  const downloadAction = attachment ? attachment.download : source !== undefined &&
    <Action label="下载 HTML" onClick={() => download(source, name)}><Download /></Action>
  const toggleButton = <TooltipButton className="icon" ref={toggle} label={expanded ? '收起画布' : '放大查看'}
    onClick={() => expanded ? close() : controls.expand(canvasId)}>{expanded ? <X /> : <Maximize2 />}</TooltipButton>
  return <div className="html-slot" data-expanded={expanded || undefined}>
    {expanded && <button className="html-return" aria-label={'收起 ' + name} onClick={close}><FileCode2 /><span>{name}</span><X /></button>}
    <dialog ref={panel} id={id} className="html-card" aria-label={name} data-expanded={expanded || undefined}
      onCancel={event => {event.preventDefault(); close()}}>
      {expanded && split && <CanvasResize {...split} controls={id} />}
      <HTMLViewer source={source} title={name} close={close} report={report} manual={manual} live={live}
        heading={heading} downloadAction={downloadAction} toggle={toggleButton} status={status} />
    </dialog>
  </div>
}
