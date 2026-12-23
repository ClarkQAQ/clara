import { t } from '../../../shared/i18n'
import { X } from 'lucide-react'
import { type Conversation, type ConversationActivity } from '../../../rpc/cloud/v1/conversations_pb'

export type ReplyNotice = Pick<ConversationActivity, 'id' | 'latestReplySequence' | 'preview' | 'previewIsAttachment'>
export function ReplyNotices({ notices, conversations, open, dismiss }: {
  notices: ReplyNotice[]
  conversations: Conversation[]
  open: (id: string) => void
  dismiss: (id: string) => void
}) {
  return <section className="reply-notices" aria-label={t('chat.notice.title')} aria-live="polite" aria-relevant="additions">
    {notices.map(notice => {
      const title = conversations.find(item => item.id === notice.id)?.title || t('chat.notice.new')
      const preview = notice.previewIsAttachment ? t('chat.notice.file') : notice.preview
      return <div className="reply-notice" key={notice.id + ':' + notice.latestReplySequence}>
        <button type="button" className="reply-notice-open" aria-label={t('chat.notice.open', { title })} onClick={() => {
          dismiss(notice.id)
          open(notice.id)
        }}>
          <strong>{title}</strong>
          {preview && <span>{preview}</span>}
        </button>
        <button type="button" className="icon" aria-label={t('chat.notice.dismiss', { title })} onClick={() => dismiss(notice.id)}><X /></button>
      </div>
    })}
  </section>
}
