import { t } from '../../shared/i18n'
import { Check, Clipboard } from 'lucide-react'
import { useState } from 'react'
import type { ErrorHandler } from '../../shared/errors/error-handler'
import type { SSHKey } from '../../rpc/cloud/v1/workspace_pb'
import { TooltipButton } from '../../shared/ui/tooltip'

export function CopyPublicKey({ value, report, iconOnly }: { value: SSHKey; report: ErrorHandler; iconOnly?: boolean }) {
  const [copied, setCopied] = useState(false)
  const label = copied ? t('connections.copiedKey') : t('connections.copyKey')
  const icon = copied ? <Check /> : <Clipboard />

  async function copy() {
    try {
      await navigator.clipboard.writeText(value.publicKey)
      setCopied(true)
    } catch (reason) {
      report(reason)
    }
  }

  if (iconOnly) return <TooltipButton label={label} className="icon" onClick={() => void copy()}>{icon}</TooltipButton>
  return <button type="button" className="chip" onClick={() => void copy()}>{icon}{label}</button>
}

export function PublicKey({ value, report }: { value: SSHKey; report: ErrorHandler }) {
  return <div className="connection-public-key">
    <code>{value.publicKey}</code>
    <CopyPublicKey value={value} report={report} />
  </div>
}
