import { t } from '../i18n'
import { useId, useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { Check, ChevronLeft, ChevronRight } from 'lucide-react'

export type SidebarMenuItem = {
  id: string
  label: string
  description?: string
  icon?: ReactNode
  trailingIcon?: ReactNode
  disabled?: boolean
  danger?: boolean
  separated?: boolean
  checked?: boolean
  checkbox?: boolean
} & ({ items: SidebarMenuItem[]; action?: never } | { action: () => void; items?: never })

const margin = 8
const gap = 5

function itemsOf(panel: HTMLElement | null) {
  return Array.from(panel?.querySelectorAll<HTMLButtonElement>('button:not(:disabled)') ?? [])
}

function fit(position: number, lower: number, upper: number) {
  return Math.max(lower, Math.min(position, upper))
}

export function SidebarMenu({ anchor, close, id, label, items, groups, footerItems, afterItems, compact, preferAbove, preferSide, className, align = 'start', clipWithin, portal, open = true }: {
  anchor: HTMLButtonElement
  close: () => void
  id?: string
  label: string
  items: SidebarMenuItem[]
  groups?: {label: string; items: SidebarMenuItem[]}[]
  footerItems?: SidebarMenuItem[]
  afterItems?: ReactNode
  compact?: boolean
  preferAbove?: boolean
  preferSide?: boolean
  className?: string
  align?: 'start' | 'end'
  clipWithin?: string
  portal?: HTMLElement
  open?: boolean
}) {
  const itemPrefix = useId()
  const popup = useRef<HTMLDivElement>(null)
  const main = useRef<HTMLDivElement>(null)
  const submenu = useRef<HTMLDivElement>(null)
  const parent = useRef<HTMLButtonElement>(null)
  const moveFocus = useRef<'main' | 'submenu' | 'parent' | undefined>('main')
  const closeRef = useRef(close)
  closeRef.current = close
  const [branch, setBranch] = useState('')
  const [stacked, setStacked] = useState(() => window.innerWidth < 640)
  const leave = useRef<number | undefined>(undefined)
  const branchItem = (item: SidebarMenuItem) => item.id === branch && item.items
  const current = branch ? items.find(branchItem) ?? groups?.flatMap(group => group.items).find(branchItem) ?? footerItems?.find(branchItem) : undefined
  const stackOpen = stacked && !!current

  function closeBranch() {
    moveFocus.current = 'parent'
    setBranch('')
  }

  function enter(item: SidebarMenuItem, focus: boolean) {
    if (!item.items) {
      setBranch('')
      return
    }
    if (focus && branch === item.id && !stacked) {
      itemsOf(submenu.current)[0]?.focus()
      return
    }
    if (focus) moveFocus.current = 'submenu'
    setBranch(item.id)
  }

  function leavePopup() {
    window.clearTimeout(leave.current)
    leave.current = window.setTimeout(() => {
      if (!submenu.current?.contains(document.activeElement)) setBranch('')
    }, 170)
  }

  useLayoutEffect(() => {
    const panel = main.current
    if (!open || !panel) return
    const viewport = window.visualViewport
    const scroller = anchor.closest(clipWithin ?? '.conversation-navigation')
    function place() {
      if (!panel) return
      const x = viewport?.offsetLeft ?? 0
      const y = viewport?.offsetTop ?? 0
      const width = viewport?.width ?? window.innerWidth
      const height = viewport?.height ?? window.innerHeight
      const right = x + width - margin
      const bottom = y + height - margin
      const box = anchor.getBoundingClientRect()
      const visible = scroller?.getBoundingClientRect()
      const clipped = clipWithin && (
        box.right <= Math.max(x, visible?.left ?? x) || box.left >= Math.min(x + width, visible?.right ?? x + width) ||
        box.bottom <= y || box.top >= y + height
      )
      if (!anchor.isConnected || !anchor.getClientRects().length ||
          clipped || (visible && (box.bottom <= visible.top || box.top >= visible.bottom))) {
        closeRef.current()
        return
      }
      setStacked(width < 640)
      const sideLeft = box.right + gap
      const showBeside = preferSide && width > 760 && sideLeft + panel.offsetWidth <= right
      const above = Math.max(0, box.top - gap - (y + margin))
      const below = Math.max(0, bottom - (box.bottom + gap))
      const showAbove = preferAbove ? above >= 240 || above >= below : !!clipWithin && below < 200 && above > below
      const available = !showBeside && (preferAbove || clipWithin) ? (showAbove ? above : below) : Math.max(0, height - margin * 2)
      panel.style.setProperty('--sidebar-popup-available-height', available + 'px')
      if (preferAbove || preferSide || clipWithin) panel.style.maxWidth = Math.max(0, width - margin * 2) + 'px'
      const anchorEdge = align === 'end' ? box.right - panel.offsetWidth : box.left
      const left = showBeside ? sideLeft : fit(anchorEdge, x + margin, right - panel.offsetWidth)
      panel.style.left = left + 'px'
      const menuTop = showBeside ? box.top : showAbove ? box.top - gap - panel.offsetHeight : box.bottom + gap
      panel.style.top = fit(menuTop, y + margin, bottom - panel.offsetHeight) + 'px'
      const child = submenu.current
      const trigger = parent.current
      if (!child || !trigger) return
      const rootBox = panel.getBoundingClientRect()
      child.style.maxHeight = Math.max(0, height - margin * 2) + 'px'
      const onRight = rootBox.right + gap + child.offsetWidth <= right
      const childLeft = onRight ? rootBox.right + gap : rootBox.left - gap - child.offsetWidth
      child.style.left = fit(childLeft, x + margin, right - child.offsetWidth) + 'px'
      child.style.top = fit(trigger.getBoundingClientRect().top - 8, y + margin, bottom - child.offsetHeight) + 'px'
    }
    const resize = new ResizeObserver(place)
    resize.observe(panel)
    if (submenu.current) resize.observe(submenu.current)
    resize.observe(anchor)
    place()
    window.addEventListener('resize', place)
    window.addEventListener('scroll', place, true)
    viewport?.addEventListener('resize', place)
    viewport?.addEventListener('scroll', place)
    return () => {
      resize.disconnect()
      window.removeEventListener('resize', place)
      window.removeEventListener('scroll', place, true)
      viewport?.removeEventListener('resize', place)
      viewport?.removeEventListener('scroll', place)
    }
  }, [anchor, branch, stacked, preferAbove, preferSide, align, clipWithin, open])

  useLayoutEffect(() => {
    if (!open) return
    const outside = (event: PointerEvent) => {
      const target = event.target as Node
      if (!popup.current?.contains(target) && !anchor.contains(target)) closeRef.current()
    }
    document.addEventListener('pointerdown', outside)
    return () => {
      window.clearTimeout(leave.current)
      document.removeEventListener('pointerdown', outside)
    }
  }, [anchor, open])

  useLayoutEffect(() => {
    if (!open) {
      setBranch('')
      moveFocus.current = 'main'
      return
    }
    if (moveFocus.current === 'submenu') itemsOf(stacked ? main.current : submenu.current)[stacked ? 1 : 0]?.focus()
    if (moveFocus.current === 'main') (itemsOf(main.current)[0] ?? main.current)?.focus()
    if (moveFocus.current === 'parent') {
      const trigger = itemsOf(main.current).find(button => button.dataset.returnFocus === 'true')
      ;(trigger ?? itemsOf(main.current)[0])?.focus({ preventScroll: true })
    }
    moveFocus.current = undefined
  }, [branch, stacked, open])

  function keyDown(event: KeyboardEvent<HTMLDivElement>, inSubmenu: boolean) {
    const buttons = itemsOf(event.currentTarget)
    const index = buttons.indexOf(document.activeElement as HTMLButtonElement)
    const length = buttons.length
    switch (event.key) {
      case 'ArrowDown':
      case 'ArrowUp':
      case 'Home':
      case 'End': {
        event.preventDefault()
        if (!length) return
        const down = event.key === 'ArrowDown'
        const next = event.key === 'Home' ? 0 : event.key === 'End' ? length - 1 :
          index < 0 ? (down ? 0 : length - 1) : (index + (down ? 1 : -1) + length) % length
        buttons[next]?.focus()
        if (!inSubmenu && branch) setBranch('')
        break
      }
      case 'ArrowRight':
        if (!inSubmenu && buttons[index]?.getAttribute('aria-haspopup') === 'menu') {
          event.preventDefault()
          buttons[index].click()
        }
        break
      case 'ArrowLeft':
      case 'Escape':
        if (event.key === 'ArrowLeft' && !inSubmenu) break
        event.preventDefault()
        event.stopPropagation()
        if (inSubmenu) closeBranch()
        else {
          close()
          anchor.focus({ preventScroll: true })
        }
        break
      case 'Tab':
        close()
        anchor.focus({ preventScroll: true })
        break
    }
  }

  const returnId = useRef('')
  if (current) returnId.current = current.id
  function actions(list: SidebarMenuItem[], nested: boolean) {
    return list.map(item => {
      const selected = !nested && item.id === branch
      const labelID = item.description ? `${itemPrefix}-${nested ? 'sub-' : ''}${item.id}` : undefined
      const descriptionID = labelID && `${labelID}-description`
      return <button
        key={item.id}
        ref={selected ? parent : undefined}
        type="button"
        role={item.checked === undefined ? 'menuitem' : item.checkbox ? 'menuitemcheckbox' : 'menuitemradio'}
        tabIndex={-1}
        aria-haspopup={item.items ? 'menu' : undefined}
        aria-expanded={item.items ? selected : undefined}
        aria-checked={item.checked}
        aria-labelledby={labelID}
        aria-describedby={descriptionID}
        className={item.danger ? 'danger' : undefined}
        data-return-focus={item.id === returnId.current}
        data-separated={item.separated}
        disabled={item.disabled}
        onPointerEnter={event => {
          if (!nested && !stacked && !item.disabled && event.pointerType === 'mouse') enter(item, false)
        }}
        onClick={() => item.items ? enter(item, true) : item.action()}
      >
        {item.icon}
        {item.description ? <span className="sidebar-menu-described">
          <span id={labelID}>{item.label}</span><small id={descriptionID}>{item.description}</small>
        </span> : <span>{item.label}</span>}
        {item.items && <ChevronRight className="sidebar-menu-trailing" aria-hidden="true" />}
        {item.checked && <Check className="sidebar-menu-trailing" aria-hidden="true" />}
        {item.trailingIcon}
      </button>
    })
  }
  return createPortal(
    <div
      ref={popup}
      inert={!open}
      onPointerEnter={() => window.clearTimeout(leave.current)}
      onPointerLeave={event => {
        if (!stacked && event.pointerType === 'mouse') leavePopup()
      }}
    >
      <div
        ref={main}
        id={id}
        className={className ? 'sidebar-popup-panel ' + className : 'sidebar-popup-panel'}
        data-compact={compact}
        data-open={open}
        role="menu"
        tabIndex={-1}
        aria-label={stackOpen ? current.label : label}
        onKeyDown={event => keyDown(event, stackOpen)}
      >
        <div className="sidebar-popup-scroll">
          {stackOpen ? <>
            <button type="button" role="menuitem" tabIndex={-1} onClick={closeBranch}>
              <ChevronLeft aria-hidden="true" /><span>{t('app.back')}</span>
            </button>
            {actions(current.items!, true)}
          </> : <>
            {actions(items, false)}
            {groups?.filter(group => group.items.length > 0).map(group => (
              <div key={group.label} className="sidebar-popup-group" role="group" aria-label={group.label}>
                <div className="sidebar-popup-group-label" aria-hidden="true">{group.label}</div>
                {actions(group.items, false)}
              </div>
            ))}
            {afterItems}
          </>}
        </div>
        {!stackOpen && !!footerItems?.length && <div className="sidebar-popup-group sidebar-popup-footer">
          {actions(footerItems, false)}
        </div>}
      </div>
      {!stacked && current && <div
        ref={submenu}
        className="sidebar-popup-panel sidebar-popup-submenu"
        role="menu"
        aria-label={current.label}
        onKeyDown={event => keyDown(event, true)}
      >
        <div className="sidebar-popup-scroll">{actions(current.items!, true)}</div>
      </div>}
    </div>,
    portal ?? document.body,
  )
}
