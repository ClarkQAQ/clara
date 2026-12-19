import { Code, ConnectError } from '@connectrpc/connect'
import { useRef, useState, type FormEvent } from 'react'
import type { CalendarSettings } from '../../../rpc/cloud/v1/calendar_pb'
import { errorMessage } from '../../../shared/errors/errors'
import { Dialog } from '../../../shared/ui/dialog'
import { Switch } from '../../../shared/ui/form-controls'
import { calendarApi } from '../calendar-api'

export function CalendarSettingsEditor({ settings, close, saved }: {
  settings: CalendarSettings
  close: () => void
  saved: (settings: CalendarSettings) => void
}) {
  const [version, setVersion] = useState(settings.version)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [latest, setLatest] = useState<CalendarSettings>()
  const lunar = useRef<HTMLInputElement>(null)
  const pending = useRef(false)

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending.current || latest) return
    const fields = new FormData(event.currentTarget)
    pending.current = true
    setBusy(true)
    setError('')
    try {
      const result = await calendarApi.updateCalendarSettings({ version, showLunar: fields.has('lunar') })
      saved(result)
    } catch (reason) {
      if (ConnectError.from(reason).code === Code.Aborted) {
        try { setLatest(await calendarApi.getCalendarSettings({})) }
        catch (loadError) { setError(errorMessage(loadError)) }
      } else setError(errorMessage(reason))
    } finally {
      pending.current = false
      setBusy(false)
    }
  }

  return <Dialog title="日历设置" initialFocus={lunar} close={close} closeDisabled={busy} className="calendar-dialog">
    <form className="work-form calendar-form" onSubmit={event => void save(event)}>
      <Switch ref={lunar} label="显示农历" name="lunar" defaultChecked={settings.showLunar} disabled={busy} />
      {error && <p className="error" role="alert">{error}</p>}
      {latest && <div className="calendar-conflict" role="status">
        <p>日历设置已更新，农历已{latest.showLunar ? '开启' : '关闭'}。</p>
        <button type="button" className="chip" onClick={() => {setVersion(latest.version);setLatest(undefined)}}>保留我的设置</button>
      </div>}
      <div className="dialog-actions">
        <button className="chip" type="button" disabled={busy} onClick={close}>取消</button>
        <button className="primary" disabled={busy || !!latest}>{busy ? '正在保存…' : '保存'}</button>
      </div>
    </form>
  </Dialog>
}
