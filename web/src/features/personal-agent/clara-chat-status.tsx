import { t } from '../../shared/i18n'
import type { ReceiptText } from './clara-receipts'

export function ClaraReceipt({text, placement}: {text?: ReceiptText; placement: 'message' | 'queue'}) {
  const delivered = t('chat.delivery.delivered')
  const read = t('chat.delivery.read')
  return <span className="clara-receipt" data-placement={placement} data-receipt={text}>
    <span className="clara-receipt-clip" aria-hidden="true">
      <span className="clara-receipt-labels">
        <span data-label="delivered" data-text={delivered} />
        <span data-label="read" data-text={read} />
      </span>
    </span>
    <span className="clara-receipt-announcement" role="status">{text && (text === 'read' ? read : delivered)}</span>
  </span>
}

export function ClaraTyping({open, name}: {open: boolean; name: string}) {
  return <div className="clara-typing-slot" data-open={open} aria-hidden={!open || undefined}>
    <div className="clara-typing-clip">
      <div className="clara-typing" role="status" aria-label={t('personal.status.processing', { name })}>
        <span aria-hidden="true" /><span aria-hidden="true" /><span aria-hidden="true" />
      </div>
    </div>
  </div>
}
