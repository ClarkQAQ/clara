import { t } from '../../../../web/src/shared/i18n'
import { useState, type ReactNode } from 'react'
import { ChevronRight } from 'lucide-react'
import { type Metric } from './metrics'

export function ContextSection({title, meta, actions, children}: {title: string; meta?: string; actions?: ReactNode; children: ReactNode}) {
  return <section className="context-section" aria-label={title}>
    <div className="context-section-heading">
      <h3>{title}</h3>
      {meta && <span>{meta}</span>}
      {actions}
    </div>
    {children}
  </section>
}

export function Metrics({ rows }: { rows: Metric[] }) {
  if (!rows.length) return null
  return <dl className="context-group context-metrics">
    {rows.map(({label, value, note}) => <div className="context-metric" key={label}>
      <dt>{label}{note && <small>{note}</small>}</dt>
      <dd>{value}</dd>
    </div>)}
  </dl>
}

export function Disclosure({label, meta, kind, children, open, onToggle}: {
  label: ReactNode; meta?: string; kind?: string; children: ReactNode; open?: boolean; onToggle?: (open: boolean) => void
}) {
  const [localOpen, setLocalOpen] = useState(false)
  const expanded = open ?? localOpen
  return <details className="context-disclosure" data-kind={kind} open={expanded} onToggle={event => {
    if (event.currentTarget.open !== expanded) (onToggle ?? setLocalOpen)(event.currentTarget.open)
  }}>
    <summary><ChevronRight aria-hidden="true" /><span>{label}</span>{meta && <small>{meta}</small>}</summary>
    {expanded && <div className="context-detail">{children}</div>}
  </details>
}

export function DetailBody({text, truncated}: {text: string; truncated: boolean}) {
  return <>
    {text && <pre>{text}</pre>}
    {truncated && <p className="context-note">{t('chat.prompts.truncated')}</p>}
  </>
}
