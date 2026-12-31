import { useCallback, useEffect, useId, useRef, useState, type ReactElement, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { t } from '../../../web/src/shared/i18n'
import { FloatingOptions } from '../../../web/src/shared/ui/dropdown'
import { DeviceStatusCard, type DeviceTarget } from './device-status-card'
import './device-preview.css'

let dismissCurrent: (() => void) | undefined

type Props = DeviceTarget & {children?: ReactNode; trigger?: ReactElement | string; hoverOnly?: boolean; className?: string}

export function DevicePreview({children, trigger, hoverOnly, className, ...target}: Props) {
  const anchor = useRef<HTMLSpanElement>(null)
  const button = useRef<HTMLButtonElement>(null)
  const popup = useId()
  const timer = useRef<number>(undefined)
  const [open, setOpen] = useState(false)
  const pinned = useRef(false)
  const label = t('connections.status', {name: target.name})
  const cancel = useCallback(() => {
    window.clearTimeout(timer.current)
    timer.current = undefined
  }, [])
  const close = useCallback(() => {
    cancel()
    pinned.current = false
    setOpen(false)
  }, [cancel])
  function show() {
    cancel()
    if (dismissCurrent !== close) dismissCurrent?.()
    dismissCurrent = close
    setOpen(true)
  }
  function leave() {
    cancel()
    if (!pinned.current && open) timer.current = window.setTimeout(close, 180)
  }
  useEffect(() => () => {
    cancel()
    if (dismissCurrent === close) dismissCurrent = undefined
  }, [cancel, close])
  useEffect(() => {
    if (!open && !hoverOnly) return
    const editor = hoverOnly ? anchor.current?.closest<HTMLElement>('[contenteditable=true]') : undefined
    function editing() {
      if (open || timer.current !== undefined) close()
    }
    function escape(event: KeyboardEvent) {
      if (event.key !== 'Escape' || event.isComposing || event.keyCode === 229) return
      event.preventDefault()
      event.stopPropagation()
      if (document.getElementById(popup)?.contains(document.activeElement)) (button.current ?? editor)?.focus({preventScroll: true})
      close()
    }
    editor?.addEventListener('beforeinput', editing, true)
    if (open) document.addEventListener('keydown', escape, true)
    return () => {
      editor?.removeEventListener('beforeinput', editing, true)
      document.removeEventListener('keydown', escape, true)
      if (open && dismissCurrent === close) dismissCurrent = undefined
    }
  }, [open, popup, close, hoverOnly])

  const content = trigger ?? target.name
  const action = !hoverOnly && <button ref={button} type="button" className={typeof content === 'string' ? 'device-preview-name' : 'device-preview-icon'}
    aria-label={label} aria-haspopup="dialog" aria-expanded={open} aria-controls={open ? popup : undefined}
    onClick={event => {
      if (pinned.current) return close()
      show()
      pinned.current = true
      if (!event.detail) requestAnimationFrame(() => document.getElementById(popup)?.focus({preventScroll: true}))
    }}>{content}</button>
  return <span ref={anchor} className={'device-preview ' + (className ?? '')}
    onPointerEnter={event => {
      if (event.pointerType === 'touch') return
      cancel()
      if (!open && !hoverOnly) timer.current = window.setTimeout(show, 340)
    }} onPointerMove={!hoverOnly ? undefined : event => {
      // Editing can move another reference under a stationary pointer.
      if (open || timer.current !== undefined || event.buttons || event.pointerType === 'touch') return
      timer.current = window.setTimeout(show, 340)
    }} onPointerLeave={leave}
    onFocus={event => {
      cancel()
      if (!open && event.target.matches(':focus-visible') && !event.target.closest('.icon')) show()
    }} onBlur={event => {
      if (!anchor.current?.contains(event.relatedTarget) && !document.getElementById(popup)?.contains(event.relatedTarget)) close()
    }} onClick={event => {
      if (anchor.current?.contains(event.target as Node) && !button.current?.contains(event.target as Node)) close()
    }}>
    {action}{children}
    {open && createPortal(<FloatingOptions anchor={anchor} root={anchor} id={popup} role="dialog" label={label}
      minWidth={344} fitContent placement={hoverOnly ? 'vertical' : 'side'} className="device-status-popup" close={close}>
      <DeviceStatusCard key={JSON.stringify([target.accountId, target.kind, target.id])} target={target} close={close} />
    </FloatingOptions>, anchor.current?.closest('dialog') ?? document.body)}
  </span>
}
