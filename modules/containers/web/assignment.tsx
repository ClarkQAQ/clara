import { useRef, useState } from 'react'
import type { Account } from '../../../web/src/rpc/cloud/v1/accounts_pb'
import { api } from '../../../web/src/shared/api/api'
import { DisplayError } from '../../../web/src/shared/errors/errors'
import { t } from '../../../web/src/shared/i18n'
import { accountNameWithIdentity } from '@clara/account/web/account-identity'
import { accountLocalInput } from '../../../web/src/shared/lib/account-time'
import { usePreferences } from '../../../web/src/shared/preferences/preferences-context'
import { DateTimePicker } from '../../../web/src/shared/ui/date/date-time-picker'
import { Dialog } from '../../../web/src/shared/ui/dialog'
import { PanelStatus } from '../../../web/src/shared/ui/forms/panels'
import { AsyncSelect, type DropdownOption } from '../../../web/src/shared/ui/dropdown'
import { Switch } from '../../../web/src/shared/ui/form-controls'
import { EditDialog } from '../../../web/src/shared/ui/forms/edit-dialog'
import { field, timeValue } from '../../../web/src/shared/ui/forms/form-data'
import { action, useContainers } from './api'
import { ContainerAccount } from './details'
import { newPolicy, type Artifact, type Container, type State } from './model'
import { IntegerField, NodeField, PolicyFields } from './policy-fields'

export function AccountAssignment({account, close}: {account: Account; close: () => void}) {
  const panel = useContainers(true)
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
    const nodeId = item?.nodeId || field(form, 'nodeId')
    await action(true, archive ? 'import' : item ? 'update' : 'create', archive?.id || item?.id, {
      accountId, name: field(form, 'name'), validUntil, retentionDays: retention,
      policy: archive ? {nodeId} : {...policy, nodeId, nodeIds: undefined, autoMigrate: false}, revision,
    })
    refresh?.()
  }}>
    {item || owner ? <dl className="log-fields">
      <dt>{t('admin.account')}</dt><dd>{owner ? accountNameWithIdentity(owner) : item && <ContainerAccount item={item} state={state} />}</dd>
      {item?.nodeId && <><dt>{t('container.node')}</dt><dd>{state.nodes[item.nodeId]?.name || item.nodeId}</dd></>}
    </dl> :
      <AsyncSelect label={t('admin.account')} placeholder={t('admin.account')} sourceKey="container-accounts"
        selected={account} change={select} load={async (search, offset, signal) => {
          const result = await api.listAccounts({search, cursor: offset ? cursor.current : ''}, {signal})
          if (!signal.aborted) cursor.current = result.nextCursor
          const options = result.accounts.map(item => ({value: item.id, label: accountNameWithIdentity(item)}))
          const total = offset + options.length
          return {options, total, nextOffset: result.nextCursor ? total : undefined}
        }} />}
    <label>{t('common.name')}<input name="name" defaultValue={item?.name || archive?.name} required /></label>
    {!item?.nodeId && <NodeField state={state} nodeId={item ? item.policy.nodeId ?? '' : undefined} />}
    <Switch label={t('container.permanent')} checked={permanent} onChange={event => setPermanent(event.target.checked)} />
    {!permanent && <div className="container-fields">
      <DateTimePicker mode="date-time" label={t('column.validUntil')} name="validUntil" timezone={timezone}
        defaultValue={item?.validUntil ? accountLocalInput(item.validUntil, timezone) : ''} required />
      <IntegerField label={t('container.retentionDays')} value={retention} min={0} change={setRetention} />
    </div>}
    {!archive && <PolicyFields {...fields} existing={!!item} />}
  </EditDialog>
}
