import { useEffect, useRef, useState } from 'react'
import { BadgeCheck, ReceiptText, Wallet } from 'lucide-react'
import { DisplayError } from './errors'
import { api } from './api'
import { accountIdentity, accountName, nostrIdentity } from './account-identity'
import { formatAccountTime } from './account-time'
import { ConfirmAction } from './dialog'
import { Connections } from './connections'
import { useErrorReporter } from './error-provider'
import { Switch } from './form-controls'
import { adminNav, type AdminSection } from './admin-route'
import { AdminEntityButton, AdminRefreshButton, AdminText, type AdminHeading } from './admin-components'
import { AdminBackup } from './admin-backup'
import { AdminBlobs } from './admin-blobs'
import { AdminFeedback } from './admin-feedback'
import { AdminSubscriptions } from './admin-billing-settings'
import { AdminBalances } from './admin-balances'
import { AdminOrders } from './admin-billing'
import { AdminRedemptionCodes } from './admin-redemption-codes'
import { AccountBillingDialog } from './admin-account-billing'
import { adminPlanLabel } from './admin-billing-values'
import { billingAmountLabel, subscriptionEndLabel } from './billing-display'
import { BillingHistory } from './billing-history'
import { ToolChannels } from './admin-tool-channels'
import { Channels, Models } from './admin-models'
import { Audit, Requests } from './admin-logs'
import { AdminRuntimeSettings } from './admin-runtime-settings'
import { CopyIcon, DesktopIcon, EditIcon, LinkIcon, PlusIcon, TrashIcon } from './openai-icons'
import type { Account } from './rpc/cloud/v1/accounts_pb'
import {
  DataTable, EditDialog, field, Filters, ListContinuation, ListStatus, mergeListRows, PanelStatus,
  RowActions, TimeRange, timeValue, usePagedList, usePanel,
} from './panels'
import { usePreferences } from './preferences'
import { PageHeading, SettingRow, SettingsGroup, StatusLabel } from './settings-components'
import type { SidebarMenuItem } from './sidebar-menu'
import { Dialog, formatBytes } from './workspace'

const panels = {
  accounts: Accounts, channels: Channels, toolChannels: ToolChannels, models: Models, requests: Requests, feedback: AdminFeedback,
  audit: Audit, blobs: AdminBlobs, backup: AdminBackup, diagnostics: Diagnostics, subscriptions: AdminSubscriptions,
  balances: AdminBalances, redemptionCodes: AdminRedemptionCodes, orders: AdminOrders,
}

export function AdminPage({section,currentAccount,onAccount}: {section:AdminSection;currentAccount:string;onAccount:(account:Account)=>void}) {
  const title=adminNav.find(([key])=>key===section)![1]
  const heading=useRef<HTMLHeadingElement>(null)
  useEffect(()=>{heading.current?.focus({preventScroll:true})},[section])
  const renderHeading: AdminHeading = actions => <PageHeading title={title} headingRef={heading} actions={actions} />
  if (section === 'settings') return <section className="page-content settings-content admin-content admin-compact-content admin-runtime-content">
    {renderHeading()}
    <AdminRuntimeSettings />
  </section>

  const Panel=panels[section]
  return <section data-admin={section} className={'page-content settings-content admin-content' + (section === 'diagnostics' || section === 'backup' ? ' admin-compact-content' : '')}>
    <Panel key={section} currentAccount={currentAccount} onAccount={onAccount} heading={renderHeading} />
  </section>
}

function Accounts({currentAccount,onAccount,heading}: {currentAccount:string;onAccount:(account:Account)=>void;heading:AdminHeading}) {
  const {timezone} = usePreferences()
  const [filter,setFilter]=useState({search:'',role:'',status:'',oldestFirst:false,from:0n,until:0n})
  const [version,setVersion]=useState(0)
  const panel = usePagedList({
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
    catch {report(new DisplayError('无法写入剪贴板，请选中链接后复制'))}
    finally {setCopying(false)}
  }
  return <>
    {heading(<>
      <AdminRefreshButton refresh={() => void panel.refresh()} />
      <button type="button" className="primary" onClick={() => setEdit('new')}><PlusIcon aria-hidden="true" />新建账号</button>
    </>)}
    <Filters variant="workspace" advanced={<>
      <label>创建顺序<select name="sort"><option value="desc">最新优先</option><option value="asc">最早优先</option></select></label>
      <TimeRange from={filter.from} until={filter.until} labelPrefix="创建" />
    </>} apply={data=>{
      setFilter({search:field(data,'search'),role:field(data,'role'),status:field(data,'status'),
        oldestFirst:field(data,'sort')==='asc',from:timeValue(data,'from',timezone,filter.from),until:timeValue(data,'until',timezone,filter.until)})
      setVersion(value=>value+1)
    }}>
      <label>搜索账号<input type="search" name="search" placeholder="名称、邮箱、Nostr 公钥或账号 ID" /></label>
      <label>角色<select name="role"><option value="">全部</option><option value="admin">管理员</option><option value="member">普通账号</option></select></label>
      <label>状态<select name="status"><option value="">全部</option><option value="enabled">已启用</option><option value="disabled">已停用</option></select></label>
    </Filters>
    <ListStatus {...panel} columns={8} />
    {panel.data && <DataTable variant="workspace" label="账号列表" columns={['账号','角色','状态','当前档位','到期时间','余额','创建时间','操作']}
      rows={panel.data.accounts.map(account => {
        const name = accountName(account)
        const overview = panel.data?.billing[account.id]
        const sub = overview?.subscription
        const plan = adminPlanLabel(overview)
        const actions: SidebarMenuItem[] = [
          {id: 'edit', label: '编辑', icon: <EditIcon aria-hidden="true" />, action: () => setEdit(account)},
          {id: 'connections', label: '管理连接', icon: <DesktopIcon aria-hidden="true" />, action: () => setConnections(account)},
          {id: 'link', label: '登录链接', icon: <LinkIcon aria-hidden="true" />, disabled: account.disabled || issuing,
            action: () => void createLink(account)},
          {id: 'subscription', label: '管理订阅', icon: <BadgeCheck aria-hidden="true" />, separated: true,
            action: () => setBilling({account, view: 'subscription'})},
          {id: 'balance', label: '调整余额', icon: <Wallet aria-hidden="true" />, action: () => setBilling({account, view: 'balance'})},
          {id: 'entries', label: '查看流水', icon: <ReceiptText aria-hidden="true" />, action: () => setBilling({account, view: 'entries'})},
        ]
        if (account.id !== currentAccount) actions.push({
          id: 'delete', label: '删除', icon: <TrashIcon aria-hidden="true" />, danger: true, separated: true,
          action: () => setRemove(account),
        })
        return {id: account.id, cells: [
          <AdminEntityButton label={name} detail={[accountIdentity(account), account.id]} onClick={() => setEdit(account)} />,
          <StatusLabel>{account.admin ? '管理员' : '普通账号'}</StatusLabel>,
          <StatusLabel tone={account.disabled ? 'warning' : 'success'}>{account.disabled ? '已停用' : '已启用'}</StatusLabel>,
          plan ? <StatusLabel tone={sub?.active ? 'success' : 'neutral'}><AdminText>{plan}</AdminText></StatusLabel> : '未订阅',
          sub?.active ? subscriptionEndLabel(sub.endsAt, timezone) : '—',
          billingAmountLabel(overview?.balance, overview?.currency ?? ''),
          formatAccountTime(account.createdAt, timezone),
          <RowActions label={`${name}的操作`} items={actions} />,
        ]}
      })} />}
    <ListContinuation {...panel} columns={8} />
    {connections && <Connections key={connections.id} report={report} admin={{account: connections, close: () => setConnections(undefined)}} />}
    {billing && (billing.view === 'entries'
      ? <Dialog className="billing-history-dialog" title="余额流水" description={accountName(billing.account)} close={() => setBilling(undefined)}>
          <BillingHistory admin view="balance" accountId={billing.account.id} />
        </Dialog>
      : <AccountBillingDialog accountId={billing.account.id} label={accountName(billing.account)} view={billing.view}
          close={() => setBilling(undefined)} refresh={panel.refresh} />)}
    {edit && <EditDialog title={edit==='new'?'新建账号':'编辑账号'} close={()=>setEdit(undefined)} save={async data=>{
      const email=field(data,'email'), password=String(data.get('password')??'')
      if (password && !email) throw new DisplayError('设置密码前请填写账号邮箱')
      const result=edit==='new'?await api.createAccount({email,password}):await api.editAccount({
        id:edit.id,email,password,displayName:field(data,'displayName'),admin:data.has('admin'),enabled:data.has('enabled'),
      })
      if (result.account?.id===currentAccount) onAccount(result.account)
      await panel.refresh()
    }}>
      <SettingsGroup className="admin-form-group" headingLevel="h3" title={edit === 'new' ? undefined : '账号资料'}>
        <label>账号邮箱<input name="email" type="email" required={edit === 'new' || !!edit.email} defaultValue={edit==='new'?'':edit.email} /></label>
        {edit !== 'new' && edit.nostrPubkey && <label>Nostr 公钥<input value={nostrIdentity(edit.nostrPubkey)} readOnly /></label>}
        {edit !== 'new' && <label>显示名称<input name="displayName" defaultValue={edit.displayName} /></label>}
        <label>{edit==='new'?'初始密码':'新密码（可选）'}<input name="password" type="password" required={edit==='new'} minLength={10} autoComplete="new-password" /></label>
      </SettingsGroup>
      {edit !== 'new' && <SettingsGroup className="admin-form-group" title="账号访问" headingLevel="h3">
        <Switch label="管理员权限" name="admin" defaultChecked={edit.admin} />
        <Switch label="启用账号" name="enabled" defaultChecked={!edit.disabled} />
      </SettingsGroup>}
    </EditDialog>}
    {remove && <ConfirmAction close={() => setRemove(undefined)} action={{
      title: '删除账号', label: '删除账号', danger: true,
      description: <p>永久删除 {accountName(remove)} 及其会话、文件索引和设备配置？</p>,
      run: async () => {
        await api.deleteAccount({id: remove.id})
        await panel.refresh()
      },
    }} />}
    {link && <Dialog title="一次性登录链接" close={()=>setLink(undefined)}>
      <div className="work-form"><p>有效至 {formatAccountTime(link.expires, timezone)}。打开后将以目标账号身份登录。</p>
        <input aria-label="登录链接" value={link.url} readOnly onFocus={event=>event.currentTarget.select()} />
        <div className="panel-actions"><button className="primary" disabled={copying} onClick={()=>void copy()}><CopyIcon />{copied?'已复制':'复制链接'}</button>
          <a className="chip" href={link.url} target="_blank" rel="noopener noreferrer">在新标签页打开</a></div>
      </div>
    </Dialog>}
  </>
}

function Diagnostics({heading}: {heading: AdminHeading}) {
  const panel=usePanel(signal=>api.getDiagnostics({}, {signal}))
  return <>
    {heading(<AdminRefreshButton refresh={() => void panel.refresh()} />)}
    <PanelStatus {...panel} />
    {panel.data && <SettingsGroup>
      <SettingRow label="SQLite 账号数"><strong>{String(panel.data.accounts)}</strong></SettingRow>
      <SettingRow label="排队任务"><strong>{String(panel.data.queued)}</strong></SettingRow>
      <SettingRow label="运行中任务"><strong>{String(panel.data.running)}</strong></SettingRow>
      <SettingRow label="Blob 对象"><strong>{String(panel.data.blobs)}</strong></SettingRow>
      <SettingRow label="Blob 存储"><strong>{formatBytes(panel.data.blobBytes)}</strong></SettingRow>
    </SettingsGroup>}
  </>
}
