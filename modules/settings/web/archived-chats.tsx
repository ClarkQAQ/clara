import { t } from '../../../web/src/shared/i18n'
import { api } from '../../../web/src/shared/api/api'
import type { Conversation } from '../../../web/src/rpc/cloud/v1/conversations_pb'
import { PageHeading, SettingRow, SettingsGroup } from '../../../web/src/shared/ui/forms/settings-components'
import type { ErrorHandler } from '../../../web/src/shared/errors/error-handler'

export function ArchivedChats({conversations, open, report}: {
  conversations: readonly Conversation[]; open: (id: string) => void; report: ErrorHandler
}) {
  const archived = conversations.filter(item => item.archived)
  return <section className="page-content settings-content">
    <PageHeading title={t('settings.archived')} />
    <SettingsGroup>
      {archived.length ? archived.map(item => <SettingRow key={item.id}
        label={<button type="button" className="settings-archive-title" onClick={() => open(item.id)}>{item.title}</button>}>
        <button type="button" className="chip" disabled={item.locked} aria-label={t('library.restore', { name: item.title })}
          onClick={() => void api.updateConversation({id: item.id, archived: false}).catch(report)}>{t('settings.restore')}</button>
      </SettingRow>) : <p className="settings-archive-empty subtle">{t('settings.emptyArchive')}</p>}
    </SettingsGroup>
  </section>
}
