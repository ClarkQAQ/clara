import { Code, ConnectError } from '@connectrpc/connect'
import { api } from './api'
import { accountName, nostrIdentity } from './account-identity'
import { formatAccountTime } from './account-time'
import { PanelStatus, usePanel } from './panels'
import { usePreferences } from './preferences'
import type { AccountReference } from './rpc/cloud/v1/observability_pb'
import { SettingsGroup, StatusLabel } from './settings-components'
import { Dialog } from './workspace'

function accountLabel(account: AccountReference) {
  return account.labelIsPlaceholder ? '已删除账号' : account.label
}

export function AccountLink({account, fallback='—', open}: {
  account?:AccountReference;fallback?:string;open:(account:AccountReference)=>void
}) {
  if (!account) return <>{fallback}</>
  return <button className="entity-reference" type="button" onClick={()=>open(account)}>{accountLabel(account)}</button>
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
  const current=panel.data
  return <Dialog title="账号信息" close={close} className="admin-detail">
    <PanelStatus {...panel} />
    <SettingsGroup>
      <dl className="log-fields">
        <dt>显示名称</dt><dd>{current ? accountName(current) : accountLabel(account)}</dd>
        <dt>账号 ID</dt><dd>{account.id}</dd>
        {current && <>
          {current.email && <><dt>邮箱</dt><dd>{current.email}</dd></>}
          {current.nostrPubkey && <><dt>Nostr 公钥</dt><dd>{nostrIdentity(current.nostrPubkey)}</dd></>}
          <dt>角色</dt><dd><StatusLabel>{current.admin ? '管理员' : '普通账号'}</StatusLabel></dd>
          <dt>状态</dt><dd><StatusLabel tone={current.disabled ? 'warning' : 'success'}>{current.disabled ? '已停用' : '已启用'}</StatusLabel></dd>
          <dt>创建时间</dt><dd>{formatAccountTime(current.createdAt, timezone)}</dd>
        </>}
        {current === null && <><dt>状态</dt><dd><StatusLabel tone="warning">已删除账号</StatusLabel></dd></>}
      </dl>
    </SettingsGroup>
  </Dialog>
}
