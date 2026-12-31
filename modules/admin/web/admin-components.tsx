import { t } from '../../../web/src/shared/i18n'
import { useCallback, useState, type ReactNode } from 'react'
import { RefreshIcon } from '../../../web/src/shared/ui/openai-icons'
import { useControlTooltip } from '../../../web/src/shared/ui/tooltip'
import './admin-components.css'

export type AdminHeading = (actions?: ReactNode) => ReactNode

export function AdminRefreshButton({refresh}: {refresh: () => void}) {
  return <button type="button" className="chip" onClick={refresh}><RefreshIcon aria-hidden="true" />{t('common.refresh')}</button>
}

function isClipped(element: HTMLElement) {
  return element.scrollWidth > element.clientWidth
}

export function AdminText({children, onClick}: {children: string; onClick?: () => void}) {
  const {enter, leave, hide, show, popover} = useControlTooltip({tooltip: children, scrollable: true})
  const [clipped, setClipped] = useState(false)
  const measure = useCallback((element: HTMLElement | null) => {
    if (!element) return
    const observer = new ResizeObserver(() => {
      const overflow = isClipped(element)
      setClipped(overflow)
      if (!overflow) hide()
    })
    observer.observe(element)
    return () => observer.disconnect()
  }, [children, hide])
  const Tag = onClick ? 'button' : 'span'
  return <>
    <Tag ref={measure} type={onClick ? 'button' : undefined} tabIndex={!onClick && clipped ? 0 : undefined}
      className={onClick ? 'admin-text workspace-table-primary' : 'admin-text'}
      onPointerOver={event => { if (isClipped(event.currentTarget)) enter(event) }} onPointerOut={leave}
      onFocus={event => {
        if (event.currentTarget.matches(':focus-visible') && isClipped(event.currentTarget)) show(event.currentTarget)
      }}
      onBlur={hide} onClick={event => {
        if (onClick) {
          hide()
          onClick()
        } else if (isClipped(event.currentTarget)) {
          event.currentTarget.focus({preventScroll: true})
          show(event.currentTarget)
        }
      }}>{children}</Tag>
    {popover}
  </>
}

export function AdminEntityButton({label, detail, onClick}: {label: string; detail?: string | string[]; onClick: () => void}) {
  const lines = Array.isArray(detail) ? detail : [detail]
  return <div className="admin-entity">
    <AdminText onClick={onClick}>{label}</AdminText>
    {[...new Set(lines)].map(line => line && line !== label && <small key={line}><AdminText>{line}</AdminText></small>)}
  </div>
}
