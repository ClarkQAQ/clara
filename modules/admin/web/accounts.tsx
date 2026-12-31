import { t } from '../../../web/src/shared/i18n'
import { BadgeCheck, Box, ReceiptText, Wallet } from 'lucide-react'
import { useState } from 'react'
import type { Account } from '../../../web/src/rpc/cloud/v1/accounts_pb'
import { api } from '../../../web/src/shared/api/api'
import { useErrorReporter } from '../../../web/src/shared/errors/error-provider'
import { DisplayError } from '../../../web/src/shared/errors/errors'
import { accountIdentity, accountName, accountNameWithIdentity, defaultAccountName, nostrIdentity } from '@clara/account/web/account-identity'
import { formatAccountTime } from '../../../web/src/shared/lib/account-time'
import { usePreferences } from '../../../web/src/shared/preferences/preferences-context'
import { ConfirmAction, Dialog } from '../../../web/src/shared/ui/dialog'
import { Switch } from '../../../web/src/shared/ui/form-controls'
import { DataTable, RowActions } from '../../../web/src/shared/ui/forms/table'
import { EditDialog } from '../../../web/src/shared/ui/forms/edit-dialog'
import { field, timeValue } from '../../../web/src/shared/ui/forms/form-data'
import { Filters, TimeRange } from '../../../web/src/shared/ui/forms/filters'
import { ListContinuation, ListStatus, mergeListRows, usePagedList } from '../../../web/src/shared/ui/forms/paged-list'
import { SettingsGroup, StatusLabel } from '../../../web/src/shared/ui/forms/settings-components'
import { CopyIcon, DesktopIcon, EditIcon, LinkIcon, PlusIcon, TrashIcon } from '../../../web/src/shared/ui/openai-icons'
import type { SidebarMenuItem } from '../../../web/src/shared/ui/sidebar-menu'
import { billingAmountLabel, subscriptionEndLabel } from '@clara/billing/web/billing-display'
import { BillingHistory } from '@clara/billing/web/orders/billing-history'
import { Connections } from '@clara/connections/web/connections'
import { AdminEntityButton, AdminRefreshButton, AdminText, type AdminHeading } from './admin-components'
import { AccountAssignment } from '@clara/containers/web/assignment'
import { AccountBillingDialog } from './billing/admin-account-billing'
import { adminPlanLabel } from './billing/admin-billing-values'

function AccountIdentityFields({account}: {account: Account}) {
  const [email, setEmail] = useState(account.email)
  return <>
    <label>{t('admin.account.email')}<input name="email" type="email" required={!!account.email} value={email}
      onChange={event => setEmail(event.target.value)} /></label>
    {account.nostrPubkey && <label>{t('admin.account.nostr')}<input value={nostrIdentity(account.nostrPubkey)} readOnly /></label>}
    <label>{t('admin.account.displayName')}<input name="displayName" placeholder={defaultAccountName(account, email)} defaultValue={account.displayName} /></label>
  </>
}

export function Accounts({currentAccount,onAccount,heading}: {currentAccount:string;onAccount:(account:Account)=>void;heading:AdminHeading}) {
  const {timezone} = usePreferences()
  const [filter,setFilter]=useState({search:'',role:'',status:'',oldestFirst:false,from:0n,until:0n})
  const [version,setVersion]=useState(0)
  const panel = usePagedList({
    changes: ['admin-accounts', 'profile', 'billing', 'admin-billing'],
    key: String(version), first: '',
    load: (cursor, signal) => api.listAccounts({
      search: filter.search, admin: filter.role ? filter.role === 'admin' : undefined,
      enabled: filter.status ? filter.status === 'enabled' : undefined,
      from: filter.from, until: filter.until, oldestFirst: filter.oldestFirst, cursor, includeBilling: true,
    }, {signal}),
    next: page => page.nextCursor,
    merge: (current, page, mode) => ({
      ...page, accounts: mergeListRows(current.accounts, page.accounts, mode, account => account.id),
      billing: mode === 'append' ? {...page.billing, ...current.billing} : {...current.billing, ...page.billing},
    }),
  })
  const [edit,setEdit]=useState<Account|'new'>()
  const [assign, setAssign] = useState<Account>()
  const [connections, setConnections] = useState<Account>()
  const [billing, setBilling] = useState<{account: Account; view: 'subscription' | 'balance' | 'entries'}>()
  const [remove,setRemove]=useState<Account>()
  const [link,setLink]=useState<{url:string;expires:bigint}>()
  const [copying,setCopying]=useState(false)
  const [copied,setCopied]=useState(false)
  const report = useErrorReporter()
  const [issuing,setIssuing]=useState(false)
  async function createLink(account:Account) {
    setIssuing(true)
    setCopied(false)
    try {
      const result=await api.issueLoginLink({id:account.id})
      setLink({url:new URL('/#login-link='+result.grant, location.origin).href,expires:result.expiresAt})
    } catch (reason) {report(reason)}
    finally {setIssuing(false)}
  }
  async function copy() {
    if (!link) return
    setCopying(true)
    try {await navigator.clipboard.writeText(link.url);setCopied(true)}
    catch {report(new DisplayError(() => t('admin.account.copyFailed')))}
    finally {setCopying(false)}
  }
  return <>
    {heading(<>
      <AdminRefreshButton refresh={() => void panel.refresh()} />
      <button type="button" className="primary" onClick={() => setEdit('new')}><PlusIcon aria-hidden="true" />{t('admin.account.new')}</button>
    </>)}
    <Filters variant="workspace" advanced={<>
      <label>{t('admin.account.sort')}<select name="sort"><option value="desc">{t('admin.account.newest')}</option><option value="asc">{t('admin.account.oldest')}</option></select></label>
      <TimeRange from={filter.from} until={filter.until}
        startLabel={t('admin.account.createdFrom')} endLabel={t('admin.account.createdUntil')} />
    </>} apply={data=>{
      setFilter({search:field(data,'search'),role:field(data,'role'),status:field(data,'status'),
        oldestFirst:field(data,'sort')==='asc',from:timeValue(data,'from',timezone,filter.from),until:timeValue(data,'until',timezone,filter.until)})
      setVersion(value=>value+1)
    }}>
      <label>{t('admin.account.search')}<input type="search" name="search" placeholder={t('admin.account.query')} /></label>
      <label>{t('admin.account.role')}<select name="role"><option value="">{t('common.all')}</option><option value="admin">{t('admin.account.admin')}</option><option value="member">{t('admin.account.member')}</option></select></label>
      <label>{t('common.status')}<select name="status"><option value="">{t('common.all')}</option><option value="enabled">{t('admin.enabled')}</option><option value="disabled">{t('admin.disabled')}</option></select></label>
    </Filters>
    <ListStatus {...panel} columns={8} />
    {panel.data && <DataTable variant="workspace" label={t('admin.account.list')} columns={['column.account','column.role','column.status','column.tier','column.expiry','column.balance','column.created','column.actions']}
      rows={panel.data.accounts.map(account => {
        const name = accountName(account)
        const overview = panel.data?.billing[account.id]
        const sub = overview?.subscription
        const plan = adminPlanLabel(overview)
        const actions: SidebarMenuItem[] = [
          {id: 'edit', label: t('common.edit'), icon: <EditIcon aria-hidden="true" />, action: () => setEdit(account)},
          {id: 'connections', label: t('admin.account.connections'), icon: <DesktopIcon aria-hidden="true" />, action: () => setConnections(account)},
          {id: 'assign', label: t('container.assignAccount'), icon: <Box aria-hidden="true" />, action: () => setAssign(account)},
          {id: 'link', label: t('admin.account.link'), icon: <LinkIcon aria-hidden="true" />, disabled: account.disabled || issuing,
            action: () => void createLink(account)},
          {id: 'subscription', label: t('admin.account.subscription'), icon: <BadgeCheck aria-hidden="true" />, separated: true,
            action: () => setBilling({account, view: 'subscription'})},
          {id: 'balance', label: t('admin.account.adjust'), icon: <Wallet aria-hidden="true" />, action: () => setBilling({account, view: 'balance'})},
          {id: 'entries', label: t('admin.account.history'), icon: <ReceiptText aria-hidden="true" />, action: () => setBilling({account, view: 'entries'})},
        ]
        if (account.id !== currentAccount) actions.push({
          id: 'delete', label: t('common.delete'), icon: <TrashIcon aria-hidden="true" />, danger: true, separated: true,
          action: () => setRemove(account),
        })
        return {id: account.id, cells: [
          <AdminEntityButton label={name} detail={[accountIdentity(account), account.id]} onClick={() => setEdit(account)} />,
          <StatusLabel>{account.admin ? t('admin.account.admin') : t('admin.account.member')}</StatusLabel>,
          <StatusLabel tone={account.disabled ? 'warning' : 'success'}>{account.disabled ? t('admin.disabled') : t('admin.enabled')}</StatusLabel>,
          plan ? <StatusLabel tone={sub?.active ? 'success' : 'neutral'}><AdminText>{plan}</AdminText></StatusLabel> : t('admin.account.unsubscribed'),
          sub?.active ? subscriptionEndLabel(sub.endsAt, timezone) : '—',
          billingAmountLabel(overview?.balance, overview?.currency ?? ''),
          formatAccountTime(account.createdAt, timezone),
          <RowActions label={t('admin.actions', {name})} items={actions} />,
        ]}
      })} />}
    <ListContinuation {...panel} columns={8} />
    {assign && <AccountAssignment account={assign} close={() => setAssign(undefined)} />}
    {connections && <Connections key={connections.id} report={report} admin={{account: connections, close: () => setConnections(undefined)}} />}
    {billing && (billing.view === 'entries'
      ? <Dialog className="billing-history-dialog" title={t('admin.account.balanceHistory')} description={accountNameWithIdentity(billing.account)} close={() => setBilling(undefined)}>
          <BillingHistory admin view="balance" accountId={billing.account.id} />
        </Dialog>
      : <AccountBillingDialog accountId={billing.account.id} label={accountNameWithIdentity(billing.account)} view={billing.view}
          close={() => setBilling(undefined)} refresh={panel.refresh} />)}
    {edit && <EditDialog title={edit==='new'?t('admin.account.new'):t('admin.account.edit')} close={()=>setEdit(undefined)} save={async data=>{
      const email=field(data,'email'), password=String(data.get('password')??'')
      if (password && !email) throw new DisplayError(() => t('admin.account.emailRequired'))
      const result=edit==='new'?await api.createAccount({email,password}):await api.editAccount({
        id:edit.id,email,password,displayName:field(data,'displayName'),admin:data.has('admin'),enabled:data.has('enabled'),
      })
      if (result.account?.id===currentAccount) onAccount(result.account)
      await panel.refresh()
    }}>
      <SettingsGroup className="admin-form-group" headingLevel="h3" title={edit === 'new' ? undefined : t('admin.account.profile')}>
        {edit === 'new' ? <label>{t('admin.account.email')}<input name="email" type="email" required /></label> : <AccountIdentityFields account={edit} />}
        <label>{edit==='new'?t('admin.account.initialPassword'):t('admin.account.newPassword')}<input name="password" type="password" required={edit==='new'} minLength={10} autoComplete="new-password" /></label>
      </SettingsGroup>
      {edit !== 'new' && <SettingsGroup className="admin-form-group" title={t('admin.account.access')} headingLevel="h3">
        <Switch label={t('admin.account.adminAccess')} name="admin" defaultChecked={edit.admin} />
        <Switch label={t('admin.account.enable')} name="enabled" defaultChecked={!edit.disabled} />
      </SettingsGroup>}
    </EditDialog>}
    {remove && <ConfirmAction close={() => setRemove(undefined)} action={{
      title: t('admin.account.delete'), label: t('admin.account.delete'), danger: true,
      description: <p>{t('admin.account.confirmDelete', {account: accountNameWithIdentity(remove)})}</p>,
      run: async () => {
        await api.deleteAccount({id: remove.id})
        await panel.refresh()
      },
    }} />}
    {link && <Dialog title={t('admin.account.oneTimeLink')} close={()=>setLink(undefined)}>
      <div className="work-form"><p>{t('admin.account.linkNotice', {date: formatAccountTime(link.expires, timezone)})}</p>
        <input aria-label={t('admin.account.link')} value={link.url} readOnly onFocus={event=>event.currentTarget.select()} />
        <div className="panel-actions"><button className="primary" disabled={copying} onClick={()=>void copy()}><CopyIcon />{copied?t('common.copied'):t('admin.account.copyLink')}</button>
          <a className="chip" href={link.url} target="_blank" rel="noopener noreferrer">{t('admin.account.openLink')}</a></div>
      </div>
    </Dialog>}
  </>
}
