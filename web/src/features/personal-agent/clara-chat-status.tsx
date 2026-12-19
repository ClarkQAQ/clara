import type { ReceiptText } from './clara-receipts'

export function ClaraReceipt({text, placement}: {text?: ReceiptText; placement: 'message' | 'queue'}) {
  const state = text === '已送达' ? 'delivered' : text === '已读' ? 'read' : undefined
  return <span className="clara-receipt" data-placement={placement} data-receipt={state}>
    <span className="clara-receipt-clip" aria-hidden="true">
      <span className="clara-receipt-labels">
        <span data-label="delivered" data-text="已送达" />
        <span data-label="read" data-text="已读" />
      </span>
    </span>
    <span className="clara-receipt-announcement" role="status">{text}</span>
  </span>
}

export function ClaraTyping({open, name}: {open: boolean; name: string}) {
  return <div className="clara-typing-slot" data-open={open} aria-hidden={!open || undefined}>
    <div className="clara-typing-clip">
      <div className="clara-typing" role="status" aria-label={`${name} 正在处理`}>
        <span aria-hidden="true" /><span aria-hidden="true" /><span aria-hidden="true" />
      </div>
    </div>
  </div>
}
