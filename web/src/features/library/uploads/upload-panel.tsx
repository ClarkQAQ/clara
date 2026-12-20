import { useArchiveJobs } from './archives'
import { useId, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { ChevronDown, CircleAlert, CircleCheck, LoaderCircle, X } from 'lucide-react'
import { useActiveDialog } from '../../../shared/errors/error-provider'
import { TooltipButton } from '../../../shared/ui/tooltip'
import type { UploadTask } from './upload-task-store'
import './upload-panel.css'

const bottomControlsSelector = '.chat-input, .home-compose, .knowledge-chat-workspace[data-docked="true"] > .knowledge-chat-window, .library-file-selection'
const controlsChangeSelector = bottomControlsSelector + ', .chat-workspace, .knowledge-chat-window'
const panelHeightLimit = 320
const panelGap = 8

function positionPanel(panel: HTMLElement, dialog: HTMLDialogElement | null) {
  const frame = panel.parentElement!
  const errorTarget = dialog ?? document.body
  const errorRegion = errorTarget.querySelector(':scope > .global-errors')
  const viewport = window.visualViewport
  let bottomControls: Element[] = []
  let animation = 0

  function position() {
    const bounds = !dialog ? frame.getBoundingClientRect() : new DOMRect(0, 0, innerWidth, innerHeight)
    const viewportLeft = viewport?.offsetLeft ?? 0
    const viewportTop = viewport?.offsetTop ?? 0
    const viewportRight = viewportLeft + (viewport?.width ?? innerWidth)
    const viewportBottom = viewportTop + (viewport?.height ?? innerHeight)
    const top = Math.max(bounds.top, viewportTop) + panelGap
    const style = getComputedStyle(panel)
    const bottom = Math.min(bounds.bottom, viewportBottom) - parseFloat(style.marginBottom)
    const right = Math.min(bounds.right, viewportRight) - parseFloat(style.marginRight)
    const width = Math.max(0, right - Math.max(bounds.left, viewportLeft) - parseFloat(style.marginLeft))
    panel.style.setProperty('--upload-panel-width', `${Math.floor(width)}px`)
    const left = right - panel.offsetWidth
    const headerHeight = panel.querySelector('header')!.offsetHeight
    const listHeight = panel.querySelector('ol')!.scrollHeight
    const height = Math.min(panelHeightLimit, headerHeight + listHeight + 2)

    const errors = errorTarget.querySelector(':scope > .global-errors')
    const obstacles = [...bottomControls, ...(errors ? [errors] : [])]
      .map(element => element.getBoundingClientRect())
      .filter(rect => rect.width > 0 && rect.height > 0 && rect.left < right && rect.right > left)
      .sort((a, b) => b.bottom - a.bottom)
    let availableBottom = bottom
    for (const rect of obstacles) {
      if (rect.top - panelGap >= availableBottom || rect.bottom + panelGap <= availableBottom - height) continue
      availableBottom = Math.max(top + headerHeight + 2, rect.top - panelGap)
    }
    panel.style.setProperty('--upload-panel-right', `${Math.ceil(Math.max(0, bounds.right - viewportRight))}px`)
    const offset = Math.max(0, bounds.bottom - viewportBottom) + bottom - availableBottom
    panel.style.setProperty('--upload-panel-bottom', `${Math.ceil(Math.max(0, offset))}px`)
    panel.style.setProperty('--upload-panel-height', `${Math.floor(Math.max(headerHeight + 2, availableBottom - top))}px`)
  }

  function schedulePosition() {
    cancelAnimationFrame(animation)
    animation = requestAnimationFrame(position)
  }

  function onErrorVisibilityChange(event: Event) {
    if (event.target instanceof Element && event.target.matches('.global-errors')) position()
  }

  const resize = new ResizeObserver(schedulePosition)
  resize.observe(panel)
  if (!dialog) resize.observe(frame)
  if (errorRegion) resize.observe(errorRegion)

  function watchBottomControls() {
    const next = [...frame.querySelectorAll(bottomControlsSelector)]
    bottomControls.filter(element => !next.includes(element)).forEach(element => resize.unobserve(element))
    next.filter(element => !bottomControls.includes(element)).forEach(element => resize.observe(element))
    bottomControls = next
    schedulePosition()
  }

  const mutations = !dialog ? new MutationObserver(records => {
    if (records.some(record => record.type === 'attributes' ? (record.target as Element).matches(controlsChangeSelector) :
      [...record.addedNodes, ...record.removedNodes].some(node =>
        node instanceof Element && (node.matches(controlsChangeSelector) || node.querySelector(controlsChangeSelector))))) watchBottomControls()
  }) : undefined
  if (mutations) {
    mutations.observe(frame, {childList: true, subtree: true, attributes: true, attributeFilter: ['hidden', 'style', 'data-docked']})
    watchBottomControls()
  }
  position()
  errorTarget.addEventListener('toggle', onErrorVisibilityChange, true)
  window.addEventListener('resize', schedulePosition)
  viewport?.addEventListener('resize', schedulePosition)
  viewport?.addEventListener('scroll', schedulePosition)
  return () => {
    cancelAnimationFrame(animation)
    mutations?.disconnect()
    resize.disconnect()
    errorTarget.removeEventListener('toggle', onErrorVisibilityChange, true)
    window.removeEventListener('resize', schedulePosition)
    viewport?.removeEventListener('resize', schedulePosition)
    viewport?.removeEventListener('scroll', schedulePosition)
  }
}

function taskText(task: UploadTask) {
  switch (task.status) {
    case 'uploading': return task.progress === undefined ? '正在上传…' : `正在上传… ${task.progress}%`
    case 'processing': return '处理中…'
    case 'succeeded': return '已上传'
    case 'failed': return task.error || '上传失败'
  }
}

export function UploadPanel({tasks, retry, dismiss}: {
  tasks: readonly UploadTask[]
  retry: (id: string) => void
  dismiss: () => void
}) {
  const dialog = useActiveDialog()
  const listId = useId()
  const ref = useRef<HTMLElement>(null)
  const toggle = useRef<HTMLButtonElement>(null)
  const [expanded, setExpanded] = useState(true)
  const archives = useArchiveJobs()
  const visible = !archives.review && (tasks.length > 0 || archives.visible)
  const total = tasks.length + archives.count
  const succeeded = tasks.filter(task => task.status === 'succeeded').length
  const failed = tasks.filter(task => task.status === 'failed').length
  const active = tasks.length - succeeded - failed
  const summary = archives.visible ? '文件传输' : active ? `正在上传 ${active} 个文件` : failed ? `${failed} 个文件上传失败` : `已上传 ${succeeded} 个文件`
  const SummaryIcon = active || archives.active ? LoaderCircle : failed || archives.failed ? CircleAlert : CircleCheck

  useLayoutEffect(() => {
    const panel = ref.current
    if (!panel?.isConnected) return
    if (dialog) panel.showPopover()
    const stopPositioning = positionPanel(panel, dialog)
    return () => {
      stopPositioning()
      if (panel.matches(':popover-open')) panel.hidePopover()
    }
  }, [dialog, visible])

  const content = <>
    <span className="upload-panel-announcement" role="status">
      {visible ? summary + (active && failed ? `，${failed} 个失败` : '') : ''}
    </span>
    {visible && <section ref={ref} className="upload-panel" aria-label="文件传输" popover={dialog ? 'manual' : undefined}>
      <header className="upload-panel-header">
        <button ref={toggle} type="button" className="upload-panel-toggle" aria-expanded={expanded} aria-controls={listId}
          onClick={() => setExpanded(!expanded)}>
          <span>{summary}</span>
          <span className="upload-panel-count" >
            <SummaryIcon aria-hidden="true" data-spinning={active + archives.active > 0 || undefined} />
            <span>{succeeded+archives.done}/{total}</span>
          </span>
          <ChevronDown className="upload-panel-chevron" aria-hidden="true" />
        </button>
        {!active && <TooltipButton className="icon upload-panel-close" label="关闭传输提示" side="above" onClick={() => {
          archives.dismiss()
          dismiss()
          setExpanded(true)
        }}><X aria-hidden="true" /></TooltipButton>}
      </header>
      <ol id={listId} className="upload-panel-list" hidden={!expanded}>
        {archives.content}
        {tasks.map(task => {
          const pending = task.status === 'uploading' || task.status === 'processing'
          const StatusIcon = pending ? LoaderCircle : task.status === 'failed' ? CircleAlert : CircleCheck
          return <li key={task.id} className="upload-panel-item" data-status={task.status}>
            <span className="upload-panel-icon"><StatusIcon aria-hidden="true" data-spinning={pending || undefined} /></span>
            <div className="upload-panel-details">
              <span className="upload-panel-name" title={task.name}>{task.name}</span>
              <span className="upload-panel-status">{taskText(task)}</span>
              {task.status === 'uploading' && task.progress !== undefined &&
                <progress className="upload-panel-progress" value={task.progress} max={100} aria-label={`${task.name} 上传进度`} />}
            </div>
            {task.status === 'failed' && <button type="button" className="chip" aria-label={`重试上传 ${task.name}`}
              onClick={event => {
                if (document.activeElement === event.currentTarget) toggle.current?.focus({preventScroll: true})
                retry(task.id)
              }}>重试</button>}
          </li>
        })}
      </ol>
    </section>}
  </>
  return <>{archives.review}{dialog && visible ? createPortal(content, dialog) : content}</>
}
