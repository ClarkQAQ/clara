import { t } from '../../../../web/src/shared/i18n'
import { Code, ConnectError } from '@connectrpc/connect'
import { useRef, useState, type FormEvent } from 'react'
import type { CalendarSettings } from '../../../../web/src/rpc/cloud/v1/calendar_pb'
import { errorMessage } from '../../../../web/src/shared/errors/errors'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { Switch } from '../../../../web/src/shared/ui/form-controls'
import { calendarApi } from '../calendar-api'

export function CalendarSettingsEditor({ settings, close, saved }: {
  settings: CalendarSettings
  close: () => void
  saved: (settings: CalendarSettings) => void
}) {
  const [version, setVersion] = useState(settings.version)
  const [busy, setBusy] = useState(false)
  const [failure, setFailure] = useState<{ reason: unknown }>()
  const error = failure ? errorMessage(failure.reason) : ''
  const [latest, setLatest] = useState<CalendarSettings>()
  const lunar = useRef<HTMLInputElement>(null)
  const pending = useRef(false)

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending.current || latest) return
    const fields = new FormData(event.currentTarget)
    pending.current = true
    setBusy(true)
    setFailure(undefined)
    try {
      const result = await calendarApi.updateCalendarSettings({ version, showLunar: fields.has('lunar') })
      saved(result)
    } catch (reason) {
      if (ConnectError.from(reason).code === Code.Aborted) {
        try { setLatest(await calendarApi.getCalendarSettings({})) }
        catch (loadError) { setFailure({ reason: loadError }) }
      } else setFailure({ reason })
    } finally {
      pending.current = false
      setBusy(false)
    }
  }

  return <Dialog title={t('calendar.settings')} initialFocus={lunar} close={close} closeDisabled={busy} className="calendar-dialog">
    <form className="work-form calendar-form" onSubmit={event => void save(event)}>
      <Switch ref={lunar} label={t('calendar.lunar')} name="lunar" defaultChecked={settings.showLunar} disabled={busy} />
      {error && <p className="error" role="alert">{error}</p>}
      {latest && <div className="calendar-conflict" role="status">
        <p>{t('calendar.settingsChanged', { state: latest.showLunar ? t('calendar.on') : t('calendar.off') })}</p>
        <button type="button" className="chip" onClick={() => {setVersion(latest.version);setLatest(undefined)}}>{t('calendar.keep')}</button>
      </div>}
      <div className="dialog-actions">
        <button className="chip" type="button" disabled={busy} onClick={close}>{t('common.cancel')}</button>
        <button className="primary" disabled={busy || !!latest}>{busy ? t('common.saving') : t('common.save')}</button>
      </div>
    </form>
  </Dialog>
}
