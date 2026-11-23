import { useEffect, useRef, useState } from 'react'
import { DisplayError } from './errors'
import { api } from './api'
import { useErrorReporter } from './error-provider'
import { Switch } from './form-controls'
import { adminNav, type AdminSection } from './admin-route'
import { AdminFeedback } from './admin-feedback'
import { AccountBillingDialog } from './admin-account-billing'
import { Channels, Models } from './admin-models'
import { Audit, Requests } from './admin-logs'
import { AdminRuntimeSettings } from './admin-runtime-settings'
import { CopyIcon, PlusIcon } from './openai-icons'
import type { Account } from './rpc/clara/v1/accounts_pb'
import { DataTable, dateLabel, EditDialog, field, Filters, Pager, PanelStatus, TimeRange, timeValue, usePagination, usePanel } from './panels'
import { Dialog, formatBytes } from './workspace'

const panels={accounts:Accounts,channels:Channels,models:Models,requests:Requests,feedback:AdminFeedback,audit:Audit,settings:AdminRuntimeSettings,diagnostics:Diagnostics}

export function AdminPage({section,currentAccount,onAccount}: {section:AdminSection;currentAccount:string;onAccount:(account:Account)=>void}) {
  const title=adminNav.find(([key])=>key===section)?.[1]
  const heading=useRef<HTMLHeadingElement>(null)
  const Panel=panels[section]
  useEffect(()=>{heading.current?.focus({preventScroll:true})},[section])
  return <section className="page-content settings-content admin-content">
    <h1 ref={heading} tabIndex={-1}>{title}</h1>
    <Panel key={section} currentAccount={currentAccount} onAccount={onAccount} />
  </section>
}

function Accounts({currentAccount,onAccount}: {currentAccount:string;onAccount:(account:Account)=>void}) {
  const [filter,setFilter]=useState({search:'',role:'',status:'',oldestFirst:false,from:0n,until:0n})
  const [version,setVersion]=useState(0)
  const page=usePagination('')
  const panel=usePanel(signal=>api.listAccounts({
    search:filter.search,admin:filter.role?filter.role==='admin':undefined,enabled:filter.status?filter.status==='enabled':undefined,
    from:filter.from,until:filter.until,oldestFirst:filter.oldestFirst,cursor:page.cursor,
  },{signal}),[version,page.cursor].join(':'))
  const [edit,setEdit]=useState<Account|'new'>()
  const [billing,setBilling]=useState<Account>()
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
      setLink({url:location.origin+'/#login-link='+result.grant,expires:result.expiresAt})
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
    <div className="panel-actions"><button className="primary" onClick={()=>setEdit('new')}><PlusIcon />新建账号</button>
      <button className="chip" onClick={()=>void panel.refresh()}>刷新</button></div>
    <Filters apply={data=>{
      setFilter({search:field(data,'search'),role:field(data,'role'),status:field(data,'status'),
        oldestFirst:field(data,'sort')==='asc',from:timeValue(data,'from'),until:timeValue(data,'until')})
      page.reset()
      setVersion(value=>value+1)
    }}>
      <label>搜索账号<input name="search" placeholder="显示名称、邮箱或账号 ID" /></label>
      <label>角色<select name="role"><option value="">全部</option><option value="admin">管理员</option><option value="member">普通账号</option></select></label>
      <label>状态<select name="status"><option value="">全部</option><option value="enabled">已启用</option><option value="disabled">已停用</option></select></label>
      <label>创建顺序<select name="sort"><option value="desc">最新优先</option><option value="asc">最早优先</option></select></label>
      <TimeRange />
    </Filters>
    <PanelStatus {...panel} />
    {panel.data && <DataTable columns={['账号','角色','状态','创建时间','操作']} rows={panel.data.accounts.map(account=>({id:account.id,cells:[
      <span><span>{account.displayName||account.email}</span><small>{account.displayName?account.email:account.id}</small></span>,
      account.admin?'管理员':'普通账号',account.disabled?'已停用':'已启用',dateLabel(account.createdAt),
      <div className="panel-actions">
        <button className="chip" onClick={()=>setEdit(account)}>编辑</button>
        <button className="chip" onClick={()=>setBilling(account)}>订阅与余额</button>
        <button className="chip" disabled={account.disabled || issuing} onClick={()=>void createLink(account)}>登录链接</button>
        {account.id!==currentAccount && <button className="chip danger" onClick={()=>setRemove(account)}>删除</button>}
      </div>,
    ]}))} />}
    <Pager previous={page.previous} next={panel.data?.nextCursor?()=>page.next(panel.data!.nextCursor):undefined} />
    {billing && <AccountBillingDialog accountId={billing.id} label={billing.displayName || billing.email} close={()=>setBilling(undefined)} />}
    {edit && <EditDialog title={edit==='new'?'新建账号':'编辑账号'} close={()=>setEdit(undefined)} save={async data=>{
      const email=field(data,'email'), password=String(data.get('password')??'')
      const result=edit==='new'?await api.createAccount({email,password}):await api.editAccount({
        id:edit.id,email,password,displayName:field(data,'displayName'),admin:data.has('admin'),enabled:data.has('enabled'),
      })
      if (result.account?.id===currentAccount) onAccount(result.account)
      await panel.refresh()
    }}>
      <label>账号邮箱<input name="email" type="email" required defaultValue={edit==='new'?'':edit.email} /></label>
      <label>{edit==='new'?'初始密码':'新密码（可选）'}<input name="password" type="password" required={edit==='new'} minLength={10} autoComplete="new-password" /></label>
      {edit!=='new' && <>
        <label>显示名称<input name="displayName" defaultValue={edit.displayName} /></label>
        <Switch label="管理员权限" name="admin" defaultChecked={edit.admin} />
        <Switch label="启用账号" name="enabled" defaultChecked={!edit.disabled} />
      </>}
    </EditDialog>}
    {remove && <EditDialog title="删除账号" close={()=>setRemove(undefined)} submit="确认删除" save={async()=>{
      await api.deleteAccount({id:remove.id})
      await panel.refresh()
    }}><p>永久删除 {remove.email} 及其会话、文件索引和设备配置？</p></EditDialog>}
    {link && <Dialog title="一次性登录链接" close={()=>setLink(undefined)}>
      <div className="work-form"><p>有效至 {dateLabel(link.expires)}。打开后将以目标账号身份登录。</p>
        <input aria-label="登录链接" value={link.url} readOnly onFocus={event=>event.currentTarget.select()} />
        <div className="panel-actions"><button className="primary" disabled={copying} onClick={()=>void copy()}><CopyIcon />{copied?'已复制':'复制链接'}</button>
          <a className="chip" href={link.url} target="_blank" rel="noopener noreferrer">在新标签页打开</a></div>
      </div>
    </Dialog>}
  </>
}

function Diagnostics() {
  const panel=usePanel(signal=>api.getDiagnostics({}, {signal}))
  return <>
    <div className="panel-actions"><button className="chip" onClick={()=>void panel.refresh()}>刷新</button></div>
    <PanelStatus {...panel} />
    {panel.data && <div className="setting-group">
      <div className="setting-row"><span>SQLite 账号数</span><strong>{String(panel.data.accounts)}</strong></div>
      <div className="setting-row"><span>排队任务</span><strong>{String(panel.data.queued)}</strong></div>
      <div className="setting-row"><span>运行中任务</span><strong>{String(panel.data.running)}</strong></div>
      <div className="setting-row"><span>Blob 对象</span><strong>{String(panel.data.blobs)}</strong></div>
      <div className="setting-row"><span>Blob 存储</span><strong>{formatBytes(panel.data.blobBytes)}</strong></div>
    </div>}
  </>
}
