import { t } from '../../../../web/src/shared/i18n'
import { useEffect, useState } from 'react'
import { DisplayError } from '../../../../web/src/shared/errors/errors'
import { CopyIcon } from '../../../../web/src/shared/ui/openai-icons'
import { TooltipButton } from '../../../../web/src/shared/ui/tooltip'

export function Action({ label, children, ...props }: React.ButtonHTMLAttributes<HTMLButtonElement> & {label: string}) {
  return <TooltipButton className="icon" label={label} side="above" {...props}>{children}</TooltipButton>
}

export function CopyAction({ text, label, tooltip, report, closeMenu }: {
  text: string; label: string; tooltip?: string; report: (error: unknown) => void; closeMenu?: () => void
}) {
  const [copied, setCopied] = useState(false)
  useEffect(() => {
    if (!copied) return
    const timer = window.setTimeout(() => setCopied(false), 1400)
    return () => window.clearTimeout(timer)
  }, [copied])
  function copy() {
    closeMenu?.()
    if (!navigator.clipboard) {
      report(new DisplayError(() => t('chat.message.clipboard')))
      return
    }
    void navigator.clipboard.writeText(text).then(() => {
      if (!closeMenu) setCopied(true)
    }).catch(report)
  }
  if (closeMenu) return <button type="button" className="nav-row" onClick={copy}><CopyIcon />{label}</button>
  return <TooltipButton className="icon" side="above" label={copied ? t('common.copied') : label}
    tooltip={copied ? undefined : tooltip} onClick={copy}><CopyIcon /></TooltipButton>
}
