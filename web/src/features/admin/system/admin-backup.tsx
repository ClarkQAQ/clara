import { useId, useState } from 'react'
import { SettingsTabs } from '../../../shared/ui/forms/settings-components'
import type { AdminHeading } from '../admin-components'
import { ExportBackup } from './export-backup'
import { ImportBackup } from './import-backup'
import './admin-backup.css'

const tabs = [{id: 'export', label: '导出'}, {id: 'import', label: '导入'}]

export function AdminBackup({heading}: {heading: AdminHeading}) {
  const tabId = useId()
  const [tab, setTab] = useState('export')
  return <>
    {heading()}
    <SettingsTabs label="备份操作" items={tabs} value={tab} onChange={setTab} id={tabId} />
    {tabs.map(({id}) => <div key={id} role="tabpanel" hidden={id !== tab}
      id={`${tabId}-${id}-panel`} aria-labelledby={`${tabId}-${id}-tab`}>
      {id === 'export' ? <ExportBackup /> : <ImportBackup />}
    </div>)}
  </>
}
