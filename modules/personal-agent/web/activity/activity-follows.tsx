import { usePageChange } from '../../../../web/src/shared/api/page-events'
import { t } from '../../../../web/src/shared/i18n'
import { useState, type RefObject } from 'react'
import { api } from '../../../../web/src/shared/api/api'
import { formatAccountTime } from '../../../../web/src/shared/lib/account-time'
import { ConfirmAction } from '../../../../web/src/shared/ui/dialog'
import { EditDialog } from '../../../../web/src/shared/ui/forms/edit-dialog'
import { field } from '../../../../web/src/shared/ui/forms/form-data'
import { PanelStatus, usePanel } from '../../../../web/src/shared/ui/forms/panels'
import { RowActions } from '../../../../web/src/shared/ui/forms/table'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import type { TickSubscription } from '../../../../web/src/rpc/cloud/v1/integrations_pb'
import { LoadingRows } from './activity-runs'

export function ActivityFollows({draft, setDraft, addFollow}: {
  draft: Partial<TickSubscription> | undefined
  setDraft: (draft?: Partial<TickSubscription>) => void
  addFollow: RefObject<HTMLButtonElement | null>
}) {
  const {timezone} = usePreferences()
  const follows = usePanel(signal => api.listTickSubscriptions({}, {signal}))
  const [removal, setRemoval] = useState<TickSubscription>()
  const refresh = follows.refresh

  usePageChange('activity', () => void refresh(true))

  return <div className="tick-activity-scroll" tabIndex={0} role="region" aria-label={t('personal.follows.title')}>
    <PanelStatus busy={false} error={follows.error} refresh={() => void refresh()} />
    {follows.busy && !follows.data && <LoadingRows label={t('personal.follows.loading')} />}
    {follows.data && (follows.data.subscriptions.length ? <ul className="tick-list">
      {follows.data.subscriptions.map(item => <li key={item.id} className="tick-row tick-follow">
        <div><span>{item.target}</span>{item.lastCheckedAt > 0n && <small>{t('personal.follows.checked', { time: formatAccountTime(item.lastCheckedAt, timezone) })}</small>}</div>
        <RowActions label={t('personal.follows.options', { target: item.target })} items={[
          {id: 'edit', label: t('common.edit'), action: () => setDraft(item)},
          {id: 'delete', label: t('personal.follows.stop'), danger: true, action: () => setRemoval(item)},
        ]} />
      </li>)}
    </ul> : <p className="tick-activity-empty subtle">{t('personal.follows.empty')}</p>)}
    {draft && <EditDialog title={draft.id ? t('personal.follows.edit') : t('personal.follows.add')} close={() => setDraft(undefined)} save={async form => {
      await api.putTickSubscription({id: draft.id, target: field(form, 'target')})
      await refresh(true)
    }}>
      <label>{t('personal.follows.target')}<input name="target" defaultValue={draft.target} required autoFocus /></label>
    </EditDialog>}
    {removal && <ConfirmAction action={{ title: t('personal.follows.stop'), description: t('personal.follows.confirm', { target: removal.target }), label: t('personal.follows.stop'), danger: true,
      run: async () => {
        await api.deleteTickSubscription({id: removal.id})
        await refresh(true)
        requestAnimationFrame(() => addFollow.current?.focus())
      },
    }} close={() => setRemoval(undefined)} />}
  </div>
}
