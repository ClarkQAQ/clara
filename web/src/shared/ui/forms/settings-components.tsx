import { useId, useLayoutEffect, useRef, type ReactNode, type Ref } from 'react'
import { ChevronRightIcon } from '../openai-icons'
import './settings-components.css'

export type PageHeadingProps = {title: string; headingRef?: Ref<HTMLHeadingElement>; actions?: ReactNode}

export function PageHeading({ title, headingRef, actions }: PageHeadingProps) {
  return <header className="settings-page-heading">
    <h1 ref={headingRef} tabIndex={-1}>{title}</h1>
    {actions && <div className="settings-page-actions">{actions}</div>}
  </header>
}

export function SettingsGroup({ title, actions, children, variant = 'open', className, headingLevel: Heading = 'h2' }: {
  title?: string; actions?: ReactNode; children: ReactNode; variant?: 'open' | 'card'; className?: string; headingLevel?: 'h2' | 'h3'
}) {
  const heading = useId()
  return <section className={['settings-group', `settings-group-${variant}`, className].filter(Boolean).join(' ')}
    aria-labelledby={title ? heading : undefined}>
    {(title || actions) && <header className="settings-group-heading">
      {title && <Heading id={heading}>{title}</Heading>}
      {actions && <div className="settings-group-actions">{actions}</div>}
    </header>}
    <div className="setting-group settings-group-body">{children}</div>
  </section>
}

export function SettingsDisclosure({ title, children, className, open }: {
  title: string; children: ReactNode; className?: string; open?: boolean
}) {
  return <details className={['settings-disclosure', className].filter(Boolean).join(' ')} open={open}>
    <summary className="settings-disclosure-trigger">
      <span>{title}</span><SettingsDisclosureChevron />
    </summary>
    {children}
  </details>
}

export function SettingsDisclosureChevron() {
  return <ChevronRightIcon className="settings-disclosure-chevron" />
}

export function SettingRow({ label, description, children, controlId, className, stacked }: {
  label: ReactNode; description?: ReactNode; children?: ReactNode; controlId?: string; className?: string; stacked?: boolean
}) {
  return <div className={['setting-row', 'settings-row', className].filter(Boolean).join(' ')} data-stacked={stacked || undefined}>
    <div className="settings-row-text">
      {controlId ? <label htmlFor={controlId}>{label}</label> : <span>{label}</span>}
      {description != null && <small>{description}</small>}
    </div>
    {children != null && <div className="settings-row-controls">{children}</div>}
  </div>
}

export function SettingsTabs<T extends string>({ label, items, value, onChange, id }: {
  label: string; items: readonly {id: T; label: string}[]; value: T; onChange: (id: T) => void; id: string
}) {
  const list = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    const tabs = list.current
    if (tabs && tabs.scrollWidth > tabs.clientWidth) {
      tabs.querySelector('[aria-selected="true"]')?.scrollIntoView({block: 'nearest', inline: 'nearest'})
    }
  }, [value])
  return <div ref={list} className="settings-tabs" role="tablist" aria-label={label}>
    {items.map((item, index) => <button key={item.id} type="button" role="tab"
      id={`${id}-${item.id}-tab`} aria-controls={`${id}-${item.id}-panel`} aria-selected={item.id === value}
      tabIndex={item.id === value ? 0 : -1} onClick={() => onChange(item.id)} onKeyDown={event => {
        const destinations = {ArrowLeft: (index - 1 + items.length) % items.length, ArrowRight: (index + 1) % items.length,
          Home: 0, End: items.length - 1}
        const target = destinations[event.key as keyof typeof destinations]
        if (target === undefined) return
        event.preventDefault()
        onChange(items[target].id)
        list.current?.querySelectorAll('button')[target]?.focus()
      }}>{item.label}</button>)}
  </div>
}

export function SettingsTabPanels<T extends string>({label, tabs, active, select, children}: {
  label: string; tabs: readonly {id: T; label: string}[]; active: T; select: (value: T) => void; children: ReactNode
}) {
  const id = useId()
  return <>
    <SettingsTabs label={label} id={id} value={active} items={tabs} onChange={select} />
    {tabs.map(tab => <div key={tab.id} role="tabpanel" id={id + '-' + tab.id + '-panel'}
      aria-labelledby={id + '-' + tab.id + '-tab'} hidden={tab.id !== active}>
      {tab.id === active && children}
    </div>)}
  </>
}

export function StatusLabel({ children, tone = 'neutral' }: {
  children: ReactNode; tone?: 'neutral' | 'success' | 'warning' | 'danger'
}) {
  return <span className="settings-status" data-tone={tone}>{children}</span>
}
