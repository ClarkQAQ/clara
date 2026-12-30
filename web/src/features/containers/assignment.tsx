import { useRef, useState } from 'react'
import type { Account } from '../../rpc/cloud/v1/accounts_pb'
import { api } from '../../shared/api/api'
import { DisplayError } from '../../shared/errors/errors'
import { t } from '../../shared/i18n'
import { accountNameWithIdentity } from '../../shared/lib/account-identity'
import { accountLocalInput } from '../../shared/lib/account-time'
import { usePreferences } from '../../shared/preferences/preferences-context'
import { DateTimePicker } from '../../shared/ui/date/date-time-picker'
import { Dialog } from '../../shared/ui/dialog'
import { PanelStatus } from '../../shared/ui/forms/panels'
import { AsyncSelect, type DropdownOption } from '../../shared/ui/dropdown'
import { Switch } from '../../shared/ui/form-controls'
import { EditDialog } from '../../shared/ui/forms/edit-dialog'
import { field, timeValue } from '../../shared/ui/forms/form-data'
import { action, useContainers } from './api'
import { newPolicy, type Artifact, type Container, type State } from './model'
import { IntegerField, PlacementFields, PolicyFields } from './policy-fields'

export function AccountAssignment({account, close}: {account: Account; close: () => void}) {
  const panel = useContainers(true, false)
  return panel.data ? <Assignment state={panel.data} owner={account} close={close} /> :
    <Dialog title={t('container.assign')} close={close}><PanelStatus {...panel} /></Dialog>
}

export function Assignment({state, item, archive, owner, close, refresh}: {
  state: State; item?: Container; archive?: Artifact; owner?: Account; close: () => void; refresh?: () => void
}) {
  const {timezone} = usePreferences()
  const [account, select] = useState<DropdownOption>()
  const [revision] = useState(item?.revision)
  const [permanent, setPermanent] = useState(!item?.validUntil)
  const [policy, setPolicy] = useState(item?.policy ?? newPolicy)
  const [retention, setRetention] = useState(item?.retentionDays ?? 7)
  const cursor = useRef('')
  const title = t(archive ? 'container.restore' : item ? 'container.update' : 'container.assign')
  const fields = {state, value: policy, change: (patch: Partial<typeof policy>) => setPolicy({...policy, ...patch})}
  return <EditDialog title={title} className="container-editor" close={close} submit={item ? undefined : title} save={async form => {
    const accountId = item?.accountId || owner?.id || account?.value
    if (!accountId) throw new DisplayError(() => t('container.accountRequired'))
    const validUntil = permanent ? 0 : Number(timeValue(form, 'validUntil', timezone, BigInt(item?.validUntil ?? 0)))
    const target = policy.nodeId ? {nodeId: policy.nodeId} : {poolIds: policy.poolIds}
    await action(true, archive ? 'import' : item ? 'update' : 'create', archive?.id || item?.id, {
      accountId, name: field(form, 'name'), validUntil, retentionDays: retention,
      policy: archive ? target : policy, revision,
    })
    refresh?.()
  }}>
    {item || owner ? <dl className="log-fields"><dt>{t('admin.account')}</dt><dd>{owner ? accountNameWithIdentity(owner) : item?.accountId}</dd></dl> :
      <AsyncSelect label={t('admin.account')} placeholder={t('admin.account')} sourceKey="container-accounts"
        selected={account} change={select} load={async (search, offset, signal) => {
          const result = await api.listAccounts({search, cursor: offset ? cursor.current : ''}, {signal})
          if (!signal.aborted) cursor.current = result.nextCursor
          const options = result.accounts.map(item => ({value: item.id, label: accountNameWithIdentity(item)}))
          const total = offset + options.length
          return {options, total, nextOffset: result.nextCursor ? total : undefined}
        }} />}
    <label>{t('common.name')}<input name="name" defaultValue={item?.name || archive?.name} required /></label>
    <Switch label={t('container.permanent')} checked={permanent} onChange={event => setPermanent(event.target.checked)} />
    {!permanent && <div className="container-fields">
      <DateTimePicker mode="date-time" label={t('column.validUntil')} name="validUntil" timezone={timezone}
        defaultValue={item?.validUntil ? accountLocalInput(item.validUntil, timezone) : ''} required />
      <IntegerField label={t('container.retentionDays')} value={retention} min={0} change={setRetention} />
    </div>}
    {archive ? <PlacementFields {...fields} /> : <PolicyFields {...fields} existing={!!item} />}
  </EditDialog>
}
