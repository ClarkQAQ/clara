import { api } from '../../shared/api/api'
import type { Conversation } from '../../rpc/cloud/v1/conversations_pb'
import { PageHeading, SettingRow, SettingsGroup } from '../../shared/ui/forms/settings-components'
import type { ErrorHandler } from '../../shared/errors/error-handler'

export function ArchivedChats({conversations, open, report}: {
  conversations: readonly Conversation[]; open: (id: string) => void; report: ErrorHandler
}) {
  const archived = conversations.filter(item => item.archived)
  return <section className="page-content settings-content">
    <PageHeading title="已归档的聊天" />
    <SettingsGroup>
      {archived.length ? archived.map(item => <SettingRow key={item.id}
        label={<button type="button" className="settings-archive-title" onClick={() => open(item.id)}>{item.title}</button>}>
        <button type="button" className="chip" disabled={item.locked} aria-label={`恢复 ${item.title}`}
          onClick={() => void api.updateConversation({id: item.id, archived: false}).catch(report)}>恢复</button>
      </SettingRow>) : <p className="settings-archive-empty subtle">暂无已归档的聊天</p>}
    </SettingsGroup>
  </section>
}
