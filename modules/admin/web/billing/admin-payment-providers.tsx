import { usePageChange } from '../../../../web/src/shared/api/page-events'
import { t } from '../../../../web/src/shared/i18n'
import { useState } from 'react'
import type { PaymentApplication } from '../../../../web/src/rpc/cloud/v1/billing_pb'
import { api } from '../../../../web/src/shared/api/api'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { RoundedTextarea, Switch } from '../../../../web/src/shared/ui/form-controls'
import { EditDialog } from '../../../../web/src/shared/ui/forms/edit-dialog'
import { field } from '../../../../web/src/shared/ui/forms/form-data'
import { PanelStatus, usePanel } from '../../../../web/src/shared/ui/forms/panels'
import { SettingsGroup, StatusLabel } from '../../../../web/src/shared/ui/forms/settings-components'
import { DataTable, RowActions } from '../../../../web/src/shared/ui/forms/table'
import { CheckIcon, EditIcon, PlusIcon } from '../../../../web/src/shared/ui/openai-icons'
import { paymentLabel, vibePay } from '@clara/billing/web/orders/order-labels'
import { AdminEntityButton, AdminRefreshButton, type AdminHeading } from '../admin-components'

export function AdminPaymentProviders({heading}: {heading: AdminHeading}) {
  const panel = usePanel(signal => api.listPaymentApplications({}, {signal}))
  usePageChange('billing', () => void panel.refresh(true))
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
      <button type="button" className="primary" disabled={!data} onClick={() => setEdit('new')}><PlusIcon />{t('admin.payment.new')}</button>
    </>)}
    <PanelStatus {...panel} />
    {data && <DataTable variant="workspace" label={t('admin.payment.app')} empty={t('admin.payment.empty')}
      columns={['column.application', 'column.provider', 'column.environment', 'column.status', 'column.actions']}
      rows={data.applications.map(app => ({id: app.id, cells: [
        <AdminEntityButton label={app.name} detail={app.appId} onClick={() => setEdit(app)} />,
        paymentLabel(app.provider, false),
        app.sandbox ? <StatusLabel tone="warning">{t('admin.payment.sandbox')}</StatusLabel> : t('admin.payment.live'),
        <StatusLabel tone={app.current ? 'success' : 'neutral'}>{app.current ? t('admin.payment.current') : app.enabled ? t('admin.enabled') : t('admin.disabled')}</StatusLabel>,
        <RowActions label={t('admin.actions', {name: app.name})} items={[
          {id: 'edit', label: t('common.edit'), icon: <EditIcon />, action: () => setEdit(app)},
          ...(app.enabled && !app.current ? [{id: 'current', label: t('admin.payment.setCurrent'), icon: <CheckIcon />,
            action: () => void update(app, true, true)}] : []),
          {id: 'toggle', label: app.enabled ? t('admin.disable') : t('common.enable'), action: () => void update(app, !app.enabled, false)},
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
  return <EditDialog title={app ? t('admin.payment.edit') : t('admin.payment.new')} className="model-editor" close={close} save={async form => {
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
      actions={<Switch label={t('common.enable')} checked={enabled} onChange={event => setEnabled(event.target.checked)} />}>
      <div className="config-grid">
        <label>{t('admin.payment.name')}<input required name="name" defaultValue={app?.name} /></label>
        <label>{t('admin.payment.environment')}<select disabled={!!app} value={sandbox ? 'sandbox' : 'production'}
          onChange={event => setSandbox(event.target.value === 'sandbox')}>
          <option value="production">{t('admin.payment.live')}</option><option value="sandbox">{t('admin.payment.sandbox')}</option>
        </select></label>
        <label>{t('admin.payment.appId')}<input required readOnly={!!app} name="appId" defaultValue={app?.appId} /></label>
        <label>{t('admin.payment.merchantId')}<input required readOnly={!!app} name="sellerId" defaultValue={app?.sellerId} /></label>
      </div>
      <label>{t('admin.payment.notifyURL')}<RoundedTextarea rows={2} readOnly value={notifyUrl} onFocus={event => event.currentTarget.select()} /></label>
      <Switch label={t('admin.payment.setCurrent')} checked={enabled && current} disabled={!enabled} onChange={event => setCurrent(event.target.checked)} />
      {sandbox && enabled && current && <p className="subtle">{t('admin.payment.sandboxWarning')}</p>}
    </SettingsGroup>
    <SettingsGroup className="config-section admin-form-group" title={t('admin.payment.keys')} headingLevel="h3">
      {app?.configured && <Switch label={t('admin.payment.replacePrivate')} checked={privateKey} onChange={event => setPrivateKey(event.target.checked)} />}
      {privateKey && <label>{t('admin.payment.private')}<RoundedTextarea required name="privateKey" autoComplete="off" rows={3} spellCheck={false} /></label>}
      {app?.configured && <Switch label={t('admin.payment.replacePublic')} checked={publicKey} onChange={event => setPublicKey(event.target.checked)} />}
      {publicKey && <label>{t('admin.payment.public')}<RoundedTextarea required name="publicKey" autoComplete="off" rows={3} spellCheck={false} /></label>}
    </SettingsGroup>
  </EditDialog>
}
