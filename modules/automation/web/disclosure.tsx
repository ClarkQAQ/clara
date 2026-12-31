import type { ReactNode } from 'react'
import { ChevronRightIcon } from '../../../web/src/shared/ui/openai-icons'

export function Disclosure({ title, children, className }: { title: string; children: ReactNode; className?: string }) {
  return <details className={'automation-disclosure ' + (className ?? '')}>
    <summary><ChevronRightIcon />{title}</summary>
    {children}
  </details>
}
