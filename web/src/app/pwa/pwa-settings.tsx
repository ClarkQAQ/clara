import { t } from '../../shared/i18n'
import { Switch } from '../../shared/ui/form-controls'
import { SettingRow, SettingsGroup } from '../../shared/ui/forms/settings-components'
import { type PwaContextValue, usePwa } from './pwa-context'

function applyMessage(pwa: PwaContextValue) {
  if (pwa.applyStatus === 'applying') return t('app.update.installing')
  if (pwa.applyStatus === 'failed') return t('app.update.failed')
  return t('app.update.available')
}

export function PwaSettings() {
  const pwa = usePwa()
  const status = pwa.paused ? t('app.update.offline') : !pwa.supported ? t('app.update.unsupported') : pwa.available || pwa.applyStatus !== 'idle' ? applyMessage(pwa) :
    !pwa.serverAvailable ? t('app.update.connect') : pwa.downloading ? t('app.update.downloading') :
    pwa.checkStatus === 'checking' ? t('app.update.checking') : pwa.checkStatus === 'failed' || pwa.downloadFailed ? t('app.update.checkFailed') : undefined
  return <SettingsGroup>
    <SettingRow label={t('app.update.automatic')}>
      <Switch label={t('app.update.automatic')} visuallyHiddenLabel checked={pwa.automatic} disabled={!pwa.supported}
        onChange={event => pwa.setAutomatic(event.target.checked)} />
    </SettingRow>
    <SettingRow label={t('app.update.title')} description={pwa.build ? <code>{pwa.build.slice(0, 12)}</code> : undefined}>
      {status && <span className="subtle" role="status">{status}</span>}
      {pwa.supported && !pwa.paused && <button type="button" className="chip" disabled={!pwa.available && !pwa.serverAvailable || pwa.checkStatus === 'checking' ||
        pwa.downloading && !pwa.available || pwa.applyStatus === 'applying'}
        onClick={pwa.available ? pwa.apply : pwa.check}>{pwa.available ? t('app.update.now') : t('app.update.check')}</button>}
    </SettingRow>
    {(pwa.installable || pwa.installed) && <SettingRow label={t('app.install.title')}>
      {pwa.installed ? <span className="subtle">{t('app.install.done')}</span> : <button type="button" className="chip" onClick={pwa.install}>{t('app.install.action')}</button>}
    </SettingRow>}
  </SettingsGroup>
}
