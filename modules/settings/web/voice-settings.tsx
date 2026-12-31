import { usePageChange } from '../../../web/src/shared/api/page-events'
import { t } from '../../../web/src/shared/i18n'
import { useEffect, useId, useState } from 'react'
import { api } from '../../../web/src/shared/api/api'
import type { ErrorHandler } from '../../../web/src/shared/errors/error-handler'
import { PanelStatus, usePanel } from '../../../web/src/shared/ui/forms/panels'
import { SettingRow, SettingsGroup } from '../../../web/src/shared/ui/forms/settings-components'

export function VoiceSettings({report}: {report: ErrorHandler}) {
  const id = useId()
  const panel = usePanel(signal => api.getSpeech({}, {signal}))
  const [voice, setVoice] = useState<string>()
  const [saving, setSaving] = useState(false)
  const speech = panel.data
  const {refresh} = panel
  usePageChange(['voice', 'models'], () => void refresh(true))
  useEffect(() => {
    const reload = () => void refresh(true)
    window.addEventListener('billing-changed', reload)
    return () => {
      window.removeEventListener('billing-changed', reload)
    }
  }, [refresh])

  async function changeVoice(selected: string) {
    setSaving(true)
    setVoice(selected)
    try {
      await api.setSpeech({voice: selected})
    } catch (reason) {
      report(reason)
    } finally {
      await refresh(true)
      setVoice(undefined)
      setSaving(false)
    }
  }

  return <SettingsGroup title={t('settings.voice')}>
    <PanelStatus {...panel} />
    {speech && (speech.voices.length ? <SettingRow label={t('settings.defaultVoice')} controlId={id}>
      <select id={id} className="speech-voice-select" value={voice ?? speech.selected} disabled={saving}
        onChange={event => void changeVoice(event.target.value)}>
        {speech.voices.map(item => <option key={item}>{item}</option>)}
      </select>
    </SettingRow> : <SettingRow label={t('settings.synthesis')}><span className="subtle">{t('settings.disabled')}</span></SettingRow>)}
  </SettingsGroup>
}
