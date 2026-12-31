import { useErrorMessage } from '../../../web/src/shared/errors/use-error-message'
import { LanguageSelect } from '../../../web/src/shared/i18n/language-select'
import { t } from '../../../web/src/shared/i18n'
import { useId, useMemo, useState } from 'react'
import { SearchSelect } from '../../../web/src/shared/ui/dropdown'
import { usePreferences } from '../../../web/src/shared/preferences/preferences-context'
import { usePwaUpdateGuard } from '../../../web/src/app/pwa/pwa-context'
import { SettingRow, SettingsGroup } from '../../../web/src/shared/ui/forms/settings-components'
import { timezoneOptions } from '../../../web/src/shared/lib/timezone-options'

export function GeneralSettings() {
  const id = useId()
  const languageId = useId()
  const { language, timezone, savedTimezone, timezoneReady, timezoneSaving, setTimezone } = usePreferences()
  const [draft, setDraft] = useState('')
  const [issue, setError] = useErrorMessage()
  const options = useMemo(() => timezoneOptions(savedTimezone), [savedTimezone])
  const selected = draft || savedTimezone
  usePwaUpdateGuard({ busy: timezoneSaving || !!language?.saving, dirty: !!draft })

  async function save(value: string) {
    setDraft(value)
    setError(undefined)
    try {
      await setTimezone(value)
      setDraft('')
    } catch (reason) { setError(reason) }
  }

  return <SettingsGroup>
    <SettingRow label={t('common.language')} controlId={languageId}>
      {language?.saving && <span className="subtle" role="status">{t('common.saving')}</span>}
      <LanguageSelect id={languageId} disabled={!language?.ready || language.saving} onSelect={language?.save} />
    </SettingRow>
    <SettingRow label={t('settings.timezone')} controlId={id} description={issue ? <span role="alert">{issue}</span>
      : timezone !== savedTimezone ? t('settings.timezoneFallback', { timezone }) : undefined}>
      {timezoneSaving && <span className="subtle" role="status">{t('common.saving')}</span>}
      <SearchSelect id={id} label={t('settings.timezone')} placeholder={t('settings.selectTimezone')} options={options}
        selected={timezoneReady ? { value: selected, label: selected } : undefined} disabled={!timezoneReady || timezoneSaving}
        change={option => void save(option.value)} />
      {issue && <button type="button" className="chip" onClick={() => void save(draft)}>{t('common.retry')}</button>}
    </SettingRow>
  </SettingsGroup>
}
