import type { ReactNode } from 'react'
import { ChevronRightIcon } from '../../../../../web/src/shared/ui/openai-icons'
import { FoldContent } from '../fold-content'

export function ExecutionStep({icon, title, preview, meta, running, failed, open, onToggle, children}: {
  icon: ReactNode
  title: ReactNode
  preview?: string
  meta?: ReactNode
  running: boolean
  failed?: boolean
  open: boolean
  onToggle: () => void
  children: ReactNode
}) {
  return <div className="execution-step" data-running={running} data-failed={failed}>
    <div className="step-header">
      <span className="step-icon" aria-hidden>{icon}</span>
      <button type="button" className="step-title" aria-expanded={open} onClick={onToggle}>
        <span className="step-words">
          <span className="step-name">{title}</span>
          {preview && <span className="step-preview">{preview}</span>}
        </span>
        {meta}
        <ChevronRightIcon className="disclosure-chevron" />
      </button>
    </div>
    <FoldContent open={open}><div className="step-body">{children}</div></FoldContent>
  </div>
}
