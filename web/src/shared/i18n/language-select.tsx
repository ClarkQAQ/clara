import { t, useLocale, type Locale } from './index'
import { chooseBrowserLocale, isLocale, languages } from './locale'

export function LanguageSelect({id, disabled, onSelect = chooseBrowserLocale}: {
  id?: string
  disabled?: boolean
  onSelect?: (value: Locale) => void
}) {
  const value = useLocale()
  return <select id={id} aria-label={t('common.language')} disabled={disabled} value={value}
    onChange={event => {
      const next = event.currentTarget.value
      if (isLocale(next)) onSelect(next)
    }}>
    {Object.entries(languages).map(([code, name]) => <option key={code} value={code} lang={code}>{name}</option>)}
  </select>
}
