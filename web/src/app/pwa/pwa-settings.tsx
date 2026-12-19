import { Switch } from '../../shared/ui/form-controls'
import { SettingRow, SettingsGroup } from '../../shared/ui/forms/settings-components'
import { type PwaContextValue, usePwa } from './pwa-context'

function applyMessage(pwa: PwaContextValue) {
  if (pwa.applyStatus === 'applying') return '正在更新…'
  if (pwa.applyStatus === 'failed') return '更新失败，请重试'
  return '有新版本可用'
}

export function PwaSettings() {
  const pwa = usePwa()
  const status = pwa.paused ? '联网后重新打开 Clara' : !pwa.supported ? '当前环境不支持应用更新' : pwa.available || pwa.applyStatus !== 'idle' ? applyMessage(pwa) :
    !pwa.serverAvailable ? '连接服务器后可检查更新' : pwa.downloading ? '正在下载更新…' :
    pwa.checkStatus === 'checking' ? '正在检查…' : pwa.checkStatus === 'failed' || pwa.downloadFailed ? '检查更新失败' : undefined
  return <SettingsGroup>
    <SettingRow label="自动更新">
      <Switch label="自动更新" visuallyHiddenLabel checked={pwa.automatic} disabled={!pwa.supported}
        onChange={event => pwa.setAutomatic(event.target.checked)} />
    </SettingRow>
    <SettingRow label="版本更新" description={pwa.build ? <code>{pwa.build.slice(0, 12)}</code> : undefined}>
      {status && <span className="subtle" role="status">{status}</span>}
      {pwa.supported && !pwa.paused && <button type="button" className="chip" disabled={!pwa.available && !pwa.serverAvailable || pwa.checkStatus === 'checking' ||
        pwa.downloading && !pwa.available || pwa.applyStatus === 'applying'}
        onClick={pwa.available ? pwa.apply : pwa.check}>{pwa.available ? '立即更新' : '检查更新'}</button>}
    </SettingRow>
    {(pwa.installable || pwa.installed) && <SettingRow label="安装应用">
      {pwa.installed ? <span className="subtle">已安装</span> : <button type="button" className="chip" onClick={pwa.install}>安装</button>}
    </SettingRow>}
  </SettingsGroup>
}
