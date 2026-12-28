import { t } from '../../../shared/i18n'
import { toJson } from '@bufbuild/protobuf'
import { AppearanceSettingsSchema, type AppearanceSettings } from '../../../rpc/cloud/v1/preferences_pb'
import { DisplayError } from '../../../shared/errors/errors'
import { parseAppearance } from '../../../shared/preferences/appearance'

export function exportTheme(appearance: AppearanceSettings) {
  const theme = toJson(AppearanceSettingsSchema, { ...appearance, expandExecution: undefined })
  const url = URL.createObjectURL(
    new Blob([JSON.stringify({ version: 1, appearance: theme }, null, 2)], {
      type: 'application/json',
    }),
  )
  const link = document.createElement('a')
  link.href = url
  link.download = 'clara-appearance.json'
  link.click()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

export async function importTheme(file: File) {
  if (file.size > 65536) throw new DisplayError(() => t('settings.profileSize'))
  const data = JSON.parse(await file.text())
  if (
    data.version !== 1 ||
    Object.keys(data).some((key) => !['version', 'appearance'].includes(key))
  )
    throw new DisplayError(() => t('settings.profileInvalid'))
  return parseAppearance(data.appearance)
}
