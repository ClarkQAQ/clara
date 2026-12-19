import { useId, useMemo, useState } from 'react'
import { SearchSelect } from '../../shared/ui/dropdown'
import { errorMessage } from '../../shared/errors/errors'
import { usePreferences } from '../../shared/preferences/preferences-context'
import { usePwaUpdateGuard } from '../../app/pwa/pwa-context'
import { SettingRow, SettingsGroup } from '../../shared/ui/forms/settings-components'
import { timezoneOptions } from '../../shared/lib/timezone-options'

export function GeneralSettings() {
  const id = useId()
  const { timezone, savedTimezone, timezoneReady, timezoneSaving, setTimezone } = usePreferences()
  const [draft, setDraft] = useState('')
  const [issue, setIssue] = useState('')
  const options = useMemo(() => timezoneOptions(savedTimezone), [savedTimezone])
  const selected = draft || savedTimezone
  usePwaUpdateGuard({ busy: timezoneSaving, dirty: !!draft })

  async function save(value: string) {
    setDraft(value)
    setIssue('')
    try {
      await setTimezone(value)
      setDraft('')
    } catch (reason) { setIssue(errorMessage(reason)) }
  }

  return <SettingsGroup>
    <SettingRow label="时区" controlId={id} description={issue ? <span role="alert">{issue}</span>
      : timezone !== savedTimezone ? `当前浏览器的时区显示暂用 ${timezone}。` : undefined}>
      {timezoneSaving && <span className="subtle" role="status">正在保存…</span>}
      <SearchSelect id={id} label="时区" placeholder="选择时区" options={options}
        selected={timezoneReady ? { value: selected, label: selected } : undefined} disabled={!timezoneReady || timezoneSaving}
        change={option => void save(option.value)} />
      {issue && <button type="button" className="chip" onClick={() => void save(draft)}>重试</button>}
    </SettingRow>
  </SettingsGroup>
}
