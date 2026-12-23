import { t } from '../i18n'
import { ChevronRight, Plus, Search } from 'lucide-react'
import { useLayoutEffect, useRef, type ComponentPropsWithRef, type ReactNode } from 'react'
import './workspace-page.css'

export function WorkspacePageHeader({ heading, actions }: { heading: ReactNode; actions?: ReactNode }) {
  return <header className="workspace-page-header">
    <div className="workspace-page-heading">{heading}</div>
    {actions && <div className="workspace-page-header-actions">{actions}</div>}
  </header>
}

export function WorkspacePageSearch({ placeholder = t('common.search'), ...input }: ComponentPropsWithRef<'input'>) {
  return <label className="workspace-page-search">
    <Search aria-hidden="true" />
    <input {...input} type="search" placeholder={placeholder} />
  </label>
}

export function WorkspaceCreateButton({ children, className, type = 'button', ...button }: ComponentPropsWithRef<'button'>) {
  return <button {...button} type={type} className={'primary workspace-page-create' + (className ? ` ${className}` : '')}>
    <Plus aria-hidden="true" />{children}
  </button>
}

type Breadcrumb = { id: string; label: string; renderLink?: (label: ReactNode) => ReactNode }

export function WorkspaceBreadcrumbs({ items }: { items: Breadcrumb[] }) {
  const list = useRef<HTMLOListElement>(null)
  const current = items.at(-1)
  useLayoutEffect(() => {
    const path = list.current
    if (!path) return
    const revealCurrent = () => {
      if (!path.contains(document.activeElement)) path.scrollLeft = path.scrollWidth
    }
    revealCurrent()
    const resize = new ResizeObserver(revealCurrent)
    resize.observe(path)
    return () => resize.disconnect()
  }, [current?.id, current?.label, items.length])

  if (!current) return null
  return <nav className="workspace-breadcrumbs" aria-label={t('shared.breadcrumbs')}>
    <ol ref={list}>
      {items.map(({ id, label, renderLink }, index) => {
        const name = <span className="workspace-breadcrumb-label" title={label}>{label}</span>
        const last = index === items.length - 1
        return <li key={id}>
          {index > 0 && <ChevronRight aria-hidden="true" />}
          {last ? <span aria-current="page">{name}</span> : renderLink ? renderLink(name) : name}
        </li>
      })}
    </ol>
  </nav>
}
