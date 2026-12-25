import type { Conversation, ConversationActivity } from '../../../rpc/cloud/v1/conversations_pb'
import { ChevronRightIcon } from '../../../shared/ui/openai-icons'
import { t } from '../../../shared/i18n'
import { pendingItems, pendingLabel, type PendingItem } from '../timeline/pending-items'

export function PendingConversations({conversations, activities, open}: {
  conversations: Conversation[]
  activities: ReadonlyMap<string, ConversationActivity>
  open: (item: PendingItem) => void
}) {
  const chats = conversations.flatMap(chat => {
    const activity = activities.get(chat.id)
    if (!activity || chat.archived || chat.locked) return []
    const items = pendingItems(activity)
    return items.length ? [{chat, items}] : []
  })
  function group(later: boolean, heading: string) {
    const rows = chats.map(({chat, items}) => {
      const targets = items.filter(item => (item.kind === 'async') === later)
      if (!targets.length) return null
      const title = <span className="sidebar-conversation-title">{chat.title}</span>
      if (targets.length === 1) return <button key={chat.id} className="nav-row pending-chat" title={chat.title}
        onClick={() => open(targets[0])}>{title}<small>{pendingLabel(targets[0])}</small></button>
      return <details key={chat.id}>
        <summary className="nav-row pending-chat" title={chat.title}>{title}<small>{t('chat.pending.count', {count: targets.length})}<ChevronRightIcon /></small></summary>
        {targets.map((item, index) => <button key={item.kind + ':' + item.key} className="nav-row pending-choice"
          onClick={() => open(item)}>{pendingLabel(item)} {index + 1}</button>)}
      </details>
    })
    if (!rows.some(Boolean)) return null
    return <section className="sidebar-section" aria-label={heading}>
      <div className="nav-caption recent-heading">{heading}</div>
      {rows}
    </section>
  }
  return <>{group(false, t('chat.pending.title'))}{group(true, t('chat.pending.later'))}</>
}
