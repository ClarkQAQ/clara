import type React from 'react'
import { TooltipButton } from './tooltip'

export function IconButton({ className = 'icon', ...props }: React.ComponentProps<typeof TooltipButton>) {
  return <TooltipButton className={className} {...props} />
}
