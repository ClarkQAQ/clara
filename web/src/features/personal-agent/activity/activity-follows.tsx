import { useEffect, useState, type RefObject } from 'react'
import { api } from '../../../shared/api/api'
import { formatAccountTime } from '../../../shared/lib/account-time'
import { ConfirmAction } from '../../../shared/ui/dialog'
import { EditDialog } from '../../../shared/ui/forms/edit-dialog'
import { field } from '../../../shared/ui/forms/form-data'
import { PanelStatus, usePanel } from '../../../shared/ui/forms/panels'
import { RowActions } from '../../../shared/ui/forms/table'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import type { TickSubscription } from '../../../rpc/cloud/v1/integrations_pb'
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

  useEffect(() => {
    const timer = window.setInterval(() => {
      if (!document.hidden) void refresh(true)
    }, 5000)
    return () => window.clearInterval(timer)
  }, [refresh])

  return <div className="tick-activity-scroll" tabIndex={0} role="region" aria-label="关注列表">
    <PanelStatus busy={false} error={follows.error} refresh={() => void refresh()} />
    {follows.busy && !follows.data && <LoadingRows label="正在加载关注" />}
    {follows.data && (follows.data.subscriptions.length ? <ul className="tick-list">
      {follows.data.subscriptions.map(item => <li key={item.id} className="tick-row tick-follow">
        <div><span>{item.target}</span>{item.lastCheckedAt > 0n && <small>上次查验 {formatAccountTime(item.lastCheckedAt, timezone)}</small>}</div>
        <RowActions label={'关注选项 ' + item.target} items={[
          {id: 'edit', label: '编辑', action: () => setDraft(item)},
          {id: 'delete', label: '取消关注', danger: true, action: () => setRemoval(item)},
        ]} />
      </li>)}
    </ul> : <p className="tick-activity-empty subtle">暂无关注</p>)}
    {draft && <EditDialog title={draft.id ? '编辑关注' : '添加关注'} close={() => setDraft(undefined)} save={async form => {
      await api.putTickSubscription({id: draft.id, target: field(form, 'target')})
      await refresh(true)
    }}>
      <label>主题或网址<input name="target" defaultValue={draft.target} required autoFocus /></label>
    </EditDialog>}
    {removal && <ConfirmAction action={{ title: '取消关注', description: `取消关注「${removal.target}」？`, label: '取消关注', danger: true,
      run: async () => {
        await api.deleteTickSubscription({id: removal.id})
        await refresh(true)
        requestAnimationFrame(() => addFollow.current?.focus())
      },
    }} close={() => setRemoval(undefined)} />}
  </div>
}
