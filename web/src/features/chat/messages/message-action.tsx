import { useEffect, useState } from 'react'
import { DisplayError } from '../../../shared/errors/errors'
import { CopyIcon } from '../../../shared/ui/openai-icons'
import { TooltipButton } from '../../../shared/ui/tooltip'

export function Action({ label, children, ...props }: React.ButtonHTMLAttributes<HTMLButtonElement> & {label: string}) {
  return <TooltipButton className="icon" label={label} side="above" {...props}>{children}</TooltipButton>
}

export function CopyAction({ text, label, tooltip, report }: {text: string; label: string; tooltip?: string; report: (error: unknown) => void}) {
  const [copied, setCopied] = useState(false)
  useEffect(() => {
    if (!copied) return
    const timer = window.setTimeout(() => setCopied(false), 1400)
    return () => window.clearTimeout(timer)
  }, [copied])
  return <TooltipButton className="icon" side="above" label={copied ? '已复制' : label} tooltip={copied ? undefined : tooltip} onClick={() => {
    if (!navigator.clipboard) {
      report(new DisplayError('当前页面无法访问剪贴板'))
      return
    }
    void navigator.clipboard.writeText(text).then(() => setCopied(true)).catch(report)
  }}><CopyIcon /></TooltipButton>
}
