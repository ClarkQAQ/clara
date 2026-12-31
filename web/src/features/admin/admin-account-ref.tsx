import { usePageChange } from '../../shared/api/page-events'
import { t } from '../../shared/i18n'
import { Code, ConnectError } from '@connectrpc/connect'
import { api } from '../../shared/api/api'
import { accountName, accountReferenceLabel, nostrIdentity } from '../../shared/lib/account-identity'
import { formatAccountTime } from '../../shared/lib/account-time'
import { PanelStatus, usePanel } from '../../shared/ui/forms/panels'
import { usePreferences } from '../../shared/preferences/preferences-context'
import type { AccountReference } from '../../rpc/cloud/v1/observability_pb'
import { SettingsGroup, StatusLabel } from '../../shared/ui/forms/settings-components'
import { Dialog } from '../../shared/ui/dialog'

export function AccountLink({account, fallback='—', open}: {
  account?:AccountReference;fallback?:string;open:(account:AccountReference)=>void
}) {
  if (!account) return <>{fallback}</>
  return <button className="entity-reference" type="button" onClick={()=>open(account)}>{accountReferenceLabel(account)}</button>
}

export function AccountInfo({account,close}: {account:AccountReference;close:()=>void}) {
  const {timezone} = usePreferences()
  const panel=usePanel(async signal=>{
    if (account.deleted) return null
    try {
      return (await api.getAdminAccount({id:account.id},{signal})).account ?? null
    } catch (reason) {
      if (ConnectError.from(reason).code===Code.NotFound) return null
      throw reason
    }
  },account.id)
  usePageChange(['profile', 'admin-accounts', 'billing', 'admin-billing'], () => void panel.refresh(true))
  const current=panel.data
  return <Dialog title={t('admin.account.info')} close={close} className="admin-detail">
    <PanelStatus {...panel} />
    <SettingsGroup>
      <dl className="log-fields">
        <dt>{t('admin.account.displayName')}</dt><dd>{current ? accountName(current) : accountReferenceLabel(account)}</dd>
        <dt>{t('admin.account.id')}</dt><dd>{account.id}</dd>
        {current && <>
          {current.email && <><dt>{t('admin.account.address')}</dt><dd>{current.email}</dd></>}
          {current.nostrPubkey && <><dt>{t('admin.account.nostr')}</dt><dd>{nostrIdentity(current.nostrPubkey)}</dd></>}
          <dt>{t('admin.account.role')}</dt><dd><StatusLabel>{current.admin ? t('admin.account.admin') : t('admin.account.member')}</StatusLabel></dd>
          <dt>{t('common.status')}</dt><dd><StatusLabel tone={current.disabled ? 'warning' : 'success'}>{current.disabled ? t('admin.disabled') : t('admin.enabled')}</StatusLabel></dd>
          <dt>{t('admin.created')}</dt><dd>{formatAccountTime(current.createdAt, timezone)}</dd>
        </>}
        {current === null && <><dt>{t('common.status')}</dt><dd><StatusLabel tone="warning">{t('admin.account.deleted')}</StatusLabel></dd></>}
      </dl>
    </SettingsGroup>
  </Dialog>
}
