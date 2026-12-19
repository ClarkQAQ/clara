import { X } from 'lucide-react'
import { type Conversation, type ConversationActivity } from '../../../rpc/cloud/v1/conversations_pb'

export type ReplyNotice = Pick<ConversationActivity, 'id' | 'latestReplySequence' | 'preview' | 'previewIsAttachment'>
export function ReplyNotices({ notices, conversations, open, dismiss }: {
  notices: ReplyNotice[]
  conversations: Conversation[]
  open: (id: string) => void
  dismiss: (id: string) => void
}) {
  return <section className="reply-notices" aria-label="回复提醒" aria-live="polite" aria-relevant="additions">
    {notices.map(notice => {
      const title = conversations.find(item => item.id === notice.id)?.title || '聊天有新回复'
      const preview = notice.previewIsAttachment ? '发送了文件' : notice.preview
      return <div className="reply-notice" key={notice.id + ':' + notice.latestReplySequence}>
        <button type="button" className="reply-notice-open" aria-label={'打开回复 ' + title} onClick={() => {
          dismiss(notice.id)
          open(notice.id)
        }}>
          <strong>{title}</strong>
          {preview && <span>{preview}</span>}
        </button>
        <button type="button" className="icon" aria-label={'关闭提醒 ' + title} onClick={() => dismiss(notice.id)}><X /></button>
      </div>
    })}
  </section>
}
