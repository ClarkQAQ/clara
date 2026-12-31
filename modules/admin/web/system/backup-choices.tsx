import { useId } from 'react'
import { Checkbox } from '../../../../web/src/shared/ui/checkbox'
import { SettingRow } from '../../../../web/src/shared/ui/forms/settings-components'
import { backupSectionLabels, type BackupSection } from './admin-backup-request'

export const allSections = Object.keys(backupSectionLabels) as BackupSection[]

export function BackupChoices({available, selected, change, disabled, descriptions}: {
  available: BackupSection[]; selected: BackupSection[]; change: (sections: BackupSection[]) => void;
  disabled: boolean; descriptions?: Partial<Record<BackupSection, string>>
}) {
  const id = useId()
  return available.map(section => {
    const field = `${id}-${section}`
    const description = descriptions?.[section]
    return <SettingRow key={section} label={backupSectionLabels[section]} controlId={field}
      description={description && <span id={field + '-description'}>{description}</span>}>
      <Checkbox id={field} className="admin-backup-checkbox" checked={selected.includes(section)} disabled={disabled}
        aria-describedby={description ? field + '-description' : undefined}
        onChange={event => change(event.target.checked ? [...selected, section] : selected.filter(item => item !== section))} />
    </SettingRow>
  })
}
