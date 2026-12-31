import { t } from '../../../../web/src/shared/i18n'
import { useId, useState } from 'react'
import { SettingsTabs } from '../../../../web/src/shared/ui/forms/settings-components'
import type { AdminHeading } from '../admin-components'
import { ExportBackup } from './export-backup'
import { ImportBackup } from './import-backup'
import './admin-backup.css'

const tabs = [{id: 'export', get label() { return t('admin.backup.export') }}, {id: 'import', get label() { return t('admin.backup.import') }}]

export function AdminBackup({heading}: {heading: AdminHeading}) {
  const tabId = useId()
  const [tab, setTab] = useState('export')
  return <>
    {heading()}
    <SettingsTabs label={t('admin.backup.action')} items={tabs} value={tab} onChange={setTab} id={tabId} />
    {tabs.map(({id}) => <div key={id} role="tabpanel" hidden={id !== tab}
      id={`${tabId}-${id}-panel`} aria-labelledby={`${tabId}-${id}-tab`}>
      {id === 'export' ? <ExportBackup /> : <ImportBackup />}
    </div>)}
  </>
}
