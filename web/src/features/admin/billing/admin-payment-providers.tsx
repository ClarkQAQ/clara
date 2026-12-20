import { useState } from 'react'
import type { PaymentApplication } from '../../../rpc/cloud/v1/billing_pb'
import { api } from '../../../shared/api/api'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { RoundedTextarea, Switch } from '../../../shared/ui/form-controls'
import { EditDialog } from '../../../shared/ui/forms/edit-dialog'
import { field } from '../../../shared/ui/forms/form-data'
import { PanelStatus, usePanel } from '../../../shared/ui/forms/panels'
import { SettingsGroup, StatusLabel } from '../../../shared/ui/forms/settings-components'
import { DataTable, RowActions } from '../../../shared/ui/forms/table'
import { CheckIcon, EditIcon, PlusIcon } from '../../../shared/ui/openai-icons'
import { paymentLabel, vibePay } from '../../billing/orders/order-labels'
import { AdminEntityButton, AdminRefreshButton, type AdminHeading } from '../admin-components'

export function AdminPaymentProviders({heading}: {heading: AdminHeading}) {
  const panel = usePanel(signal => api.listPaymentApplications({}, {signal}))
  const [edit, setEdit] = useState<PaymentApplication | 'new'>()
  const report = useErrorReporter()
  const data = panel.data

  async function refresh() {
    await panel.refresh(true)
    window.dispatchEvent(new Event('billing-changed'))
  }
  async function update(application: PaymentApplication, enabled: boolean, current: boolean) {
    try {
      await api.putPaymentApplication({application: {...application, enabled, current}})
      await refresh()
    } catch (error) {
      report(error)
      await panel.refresh(true)
    }
  }
  return <>
    {heading(<>
      <AdminRefreshButton refresh={() => void panel.refresh()} />
      <button type="button" className="primary" disabled={!data} onClick={() => setEdit('new')}><PlusIcon />新建收款应用</button>
    </>)}
    <PanelStatus {...panel} />
    {data && <DataTable variant="workspace" label="收款应用" empty="暂无收款应用"
      columns={['收款应用', '提供商', '环境', '状态', '操作']}
      rows={data.applications.map(app => ({id: app.id, cells: [
        <AdminEntityButton label={app.name} detail={app.appId} onClick={() => setEdit(app)} />,
        paymentLabel(app.provider, false),
        app.sandbox ? <StatusLabel tone="warning">沙箱</StatusLabel> : '正式',
        <StatusLabel tone={app.current ? 'success' : 'neutral'}>{app.current ? '当前收款' : app.enabled ? '已启用' : '已停用'}</StatusLabel>,
        <RowActions label={app.name + '的操作'} items={[
          {id: 'edit', label: '编辑', icon: <EditIcon />, action: () => setEdit(app)},
          ...(app.enabled && !app.current ? [{id: 'current', label: '设为当前收款应用', icon: <CheckIcon />,
            action: () => void update(app, true, true)}] : []),
          {id: 'toggle', label: app.enabled ? '停用' : '启用', action: () => void update(app, !app.enabled, false)},
        ]} />,
      ]}))} />}
    {edit && data && <ApplicationEditor app={edit === 'new' ? undefined : edit} notifyUrl={data.notifyUrl}
      close={() => setEdit(undefined)} refresh={refresh} />}
  </>
}

function ApplicationEditor({app, notifyUrl, close, refresh}: {
  app?: PaymentApplication; notifyUrl: string; close: () => void; refresh: () => Promise<void>
}) {
  const [enabled, setEnabled] = useState(app?.enabled ?? true)
  const [current, setCurrent] = useState(app?.current ?? false)
  const [sandbox, setSandbox] = useState(app?.sandbox ?? false)
  const [privateKey, setPrivateKey] = useState(!app?.configured)
  const [publicKey, setPublicKey] = useState(!app?.configured)
  return <EditDialog title={app ? '编辑收款应用' : '新建收款应用'} className="model-editor" close={close} save={async form => {
    await api.putPaymentApplication({
      application: {
        id: app?.id, revision: app?.revision, name: field(form, 'name'), provider: vibePay, enabled, current: enabled && current,
        sandbox, appId: field(form, 'appId'), sellerId: field(form, 'sellerId'),
      },
      privateKey: field(form, 'privateKey'), publicKey: field(form, 'publicKey'),
    })
    await refresh()
  }}>
    <SettingsGroup className="config-section admin-form-group" title={paymentLabel(vibePay, false)} headingLevel="h3"
      actions={<Switch label="启用" checked={enabled} onChange={event => setEnabled(event.target.checked)} />}>
      <div className="config-grid">
        <label>应用名称<input required name="name" defaultValue={app?.name} /></label>
        <label>环境<select disabled={!!app} value={sandbox ? 'sandbox' : 'production'}
          onChange={event => setSandbox(event.target.value === 'sandbox')}>
          <option value="production">正式</option><option value="sandbox">沙箱</option>
        </select></label>
        <label>App ID<input required readOnly={!!app} name="appId" defaultValue={app?.appId} /></label>
        <label>收款方 ID<input required readOnly={!!app} name="sellerId" defaultValue={app?.sellerId} /></label>
      </div>
      <label>异步通知地址<RoundedTextarea rows={2} readOnly value={notifyUrl} onFocus={event => event.currentTarget.select()} /></label>
      <Switch label="设为当前收款应用" checked={enabled && current} disabled={!enabled} onChange={event => setCurrent(event.target.checked)} />
      {sandbox && enabled && current && <p className="subtle">沙箱支付成功会增加余额或发放套餐权益。</p>}
    </SettingsGroup>
    <SettingsGroup className="config-section admin-form-group" title="RSA2 密钥" headingLevel="h3">
      {app?.configured && <Switch label="替换应用私钥" checked={privateKey} onChange={event => setPrivateKey(event.target.checked)} />}
      {privateKey && <label>应用私钥<RoundedTextarea required name="privateKey" autoComplete="off" rows={3} spellCheck={false} /></label>}
      {app?.configured && <Switch label="替换支付宝公钥" checked={publicKey} onChange={event => setPublicKey(event.target.checked)} />}
      {publicKey && <label>支付宝公钥<RoundedTextarea required name="publicKey" autoComplete="off" rows={3} spellCheck={false} /></label>}
    </SettingsGroup>
  </EditDialog>
}
