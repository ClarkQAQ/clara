import { t } from '../../../../web/src/shared/i18n'
import { X } from 'lucide-react'
import type { Conversation, ConversationActivity } from '../../../../web/src/rpc/cloud/v1/conversations_pb'
import { type PendingItem, pendingLabel } from './pending-items'

export type ReplyNotice = Pick<ConversationActivity, 'id' | 'latestReplySequence' | 'preview' | 'previewIsAttachment'> & { targets: PendingItem[]; failedTurnId?: string; explicitReply: boolean }

export function ReplyNotices({ notices, conversations, open, dismiss }: {
  notices: ReplyNotice[]
  conversations: Conversation[]
  open: (id: string, target?: PendingItem) => void
  dismiss: (id: string) => void
}) {
  if (!notices.length) return null
  return <section className="reply-notices" aria-label={t('chat.notice.title')} aria-live="polite" aria-relevant="additions">
    <div className="reply-notice">
      <div className="reply-notice-group">
        {notices.map(notice => {
          const title = conversations.find(item => item.id === notice.id)?.title || t('chat.notice.new')
          const [target] = notice.targets
          const preview = target ? pendingLabel(target) : notice.failedTurnId ? t('chat.pending.failure') : notice.previewIsAttachment ? t('chat.notice.file') : notice.preview
          return <button key={notice.id} type="button" className="reply-notice-open" onClick={() => {
            dismiss(notice.id)
            open(notice.id, target)
          }}>
            <strong>{title}</strong>
            {preview && <span>{preview}</span>}
          </button>
        })}
      </div>
      <button type="button" className="icon" aria-label={t('common.close')} onClick={() => dismiss('')}><X /></button>
    </div>
  </section>
}
