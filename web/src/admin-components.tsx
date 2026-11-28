import type { ReactNode } from 'react'
import { RefreshIcon } from './openai-icons'
import './admin-components.css'

export type AdminHeading = (actions?: ReactNode) => ReactNode

export function AdminRefreshButton({refresh}: {refresh: () => void}) {
  return <button type="button" className="chip" onClick={refresh}><RefreshIcon aria-hidden="true" />刷新</button>
}

export function AdminEntityButton({label, detail, onClick}: {label: string; detail?: string; onClick: () => void}) {
  return <div className="admin-entity">
    <button type="button" className="workspace-table-primary" onClick={onClick}>{label}</button>
    {detail && <small>{detail}</small>}
  </div>
}
