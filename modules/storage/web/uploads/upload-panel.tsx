import { t } from '../../../../web/src/shared/i18n'
import { useId, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { ChevronDown, CircleAlert, CircleCheck, LoaderCircle, X } from 'lucide-react'
import { useActiveDialog, useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { TooltipButton } from '../../../../web/src/shared/ui/tooltip'
import { ArchiveRow, useArchiveJobs } from './archives'
import { pendingUpload, showTransfersEvent, type UploadTask } from './upload-task-store'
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
    case 'uploading': return task.progress === undefined ? t('library.uploading') : t('library.progressPercent', { percent: task.progress })
    case 'processing': return t('common.processing')
    case 'succeeded': return t('library.uploaded')
    case 'failed': return task.error || t('library.uploadFailed')
  }
}

export function UploadPanel({accountId, tasks, retry, clearFinished}: {
  accountId: string
  tasks: readonly UploadTask[]
  retry: (id: string) => void
  clearFinished: (finished: readonly UploadTask[]) => void
}) {
  const dialog = useActiveDialog()
  const report = useErrorReporter()
  const listId = useId()
  const ref = useRef<HTMLElement>(null)
  const list = useRef<HTMLOListElement>(null)
  const toggle = useRef<HTMLButtonElement>(null)
  const [expanded, setExpanded] = useState(true)
  const [clearing, setClearing] = useState(false)
  const archives = useArchiveJobs()
  const dismissKey = 'clara:transfers-dismissed:' + accountId
  const [dismissed] = useState(() => Number(sessionStorage.getItem(dismissKey)) || 0)
  const [open, setOpen] = useState<boolean>()
  const unseen = archives.jobs.some(job => job.state !== 'cancelled' && job.updated_at > dismissed)
  const visible = !archives.review && (open ?? unseen)
  const rows = [
    ...tasks.map(task => ({createdAt: task.createdAt, task})),
    ...archives.jobs.map(job => ({createdAt: job.created_at, job})),
  ].sort((a, b) => b.createdAt - a.createdAt)
  const finished = tasks.filter(task => !pendingUpload(task))
  const finishedCount = finished.length + archives.finishedCount
  const failed = archives.failed || finished.some(task => task.status === 'failed')
  const active = archives.active || tasks.length > finished.length
  const canClear = archives.canClear || finished.length > 0
  const SummaryIcon = active ? LoaderCircle : failed ? CircleAlert : CircleCheck

  async function clear() {
    setOpen(true)
    setClearing(true)
    try {
      if (archives.canClear) await archives.clear()
      clearFinished(finished)
    } catch (reason) {
      report(reason)
    } finally {
      setClearing(false)
    }
  }

  function close() {
    const latest = archives.jobs.reduce((last, job) => Math.max(last, job.updated_at), dismissed)
    sessionStorage.setItem(dismissKey, String(latest))
    setOpen(false)
  }

  useLayoutEffect(() => {
    function show() {
      setOpen(true)
      setExpanded(true)
      list.current?.scrollTo(0, 0)
    }
    window.addEventListener(showTransfersEvent, show)
    return () => window.removeEventListener(showTransfersEvent, show)
  }, [])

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
      {visible && t('library.transferStatus', { done: finishedCount, total: rows.length, warning: failed ? t('library.attention') : '' })}
    </span>
    {visible && <section ref={ref} className="upload-panel" aria-label={t('library.transfers')} popover={dialog ? 'manual' : undefined}>
      <header className="upload-panel-header">
        <button ref={toggle} type="button" className="upload-panel-toggle" aria-expanded={expanded} aria-controls={listId}
          onClick={() => setExpanded(!expanded)}>
          <span>{t('library.transfers')}</span>
          {rows.length > 0 && <span className="upload-panel-count">
            <SummaryIcon aria-hidden="true" data-spinning={active || undefined} />
            <span>{finishedCount}/{rows.length}</span>
          </span>}
          <ChevronDown className="upload-panel-chevron" aria-hidden="true" />
        </button>
        <TooltipButton className="upload-panel-clear" label={t('library.clearHistory')} side="above"
          disabled={!canClear || clearing} onClick={() => void clear()}>{clearing ? t('library.clearing') : t('library.clearHistoryAction')}</TooltipButton>
        <TooltipButton className="icon upload-panel-close" label={t('library.closeTransfers')} side="above" onClick={close}>
          <X aria-hidden="true" />
        </TooltipButton>
      </header>
      <ol id={listId} ref={list} className="upload-panel-list" hidden={!expanded}>
        {rows.length === 0 && !archives.continuation && <li className="upload-panel-item upload-panel-empty">{t('library.noHistory')}</li>}
        {rows.map(row => {
          if ('job' in row) return <ArchiveRow key={row.job.id} job={row.job} review={archives.setReview} />
          const {task} = row
          const pending = pendingUpload(task)
          const StatusIcon = pending ? LoaderCircle : task.status === 'failed' ? CircleAlert : CircleCheck
          return <li key={task.id} className="upload-panel-item" data-status={task.status}>
            <span className="upload-panel-icon"><StatusIcon aria-hidden="true" data-spinning={pending || undefined} /></span>
            <div className="upload-panel-details">
              <span className="upload-panel-name" title={task.name}>{task.name}</span>
              <span className="upload-panel-status">{taskText(task)}</span>
              {task.status === 'uploading' && task.progress !== undefined &&
                <progress className="upload-panel-progress" value={task.progress} max={100} aria-label={t('library.progressLabel', { name: task.name })} />}
            </div>
            {task.status === 'failed' && <button type="button" className="chip" aria-label={t('library.retryUpload', { name: task.name })}
              onClick={event => {
                if (document.activeElement === event.currentTarget) toggle.current?.focus({preventScroll: true})
                retry(task.id)
              }}>{t('common.retry')}</button>}
          </li>
        })}
        {archives.continuation}
      </ol>
    </section>}
  </>
  return <>{archives.review}{dialog && visible ? createPortal(content, dialog) : content}</>
}
