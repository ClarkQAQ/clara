import { useEffect, useState } from 'react'
import { chooseDesktopFolder, desktopCall, nativeRequest, type DesktopStatus, type DesktopWorkspace } from './desktop-api'
import { Switch } from './form-controls'
import { SettingRow, SettingsGroup } from './settings-components'

const native = {kind: 'native'} as const

export function DesktopSettings({report}: {report: (error: unknown) => void}) {
  const [status, setStatus] = useState<DesktopStatus>()
  const [workspaces, setWorkspaces] = useState<DesktopWorkspace[]>([])
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    const controller = new AbortController()
    void nativeRequest<DesktopStatus>('status', {}, controller.signal).then(setStatus)
      .catch(reason => { if (!controller.signal.aborted) report(reason) })
    void desktopCall(native, 'workspaces', {}, controller.signal).then(result => setWorkspaces(result.workspaces ?? []))
      .catch(reason => { if (!controller.signal.aborted) report(reason) })
    return () => controller.abort()
  }, [report])

  async function change(change: Partial<Pick<DesktopStatus, 'menuBar' | 'background'>>) {
    if (!status || busy) return
    const {menuBar, background} = {...status, ...change}
    setBusy(true)
    try {
      await nativeRequest('preferences', {menuBar, background})
      setStatus({...status, menuBar, background})
    } catch (reason) { report(reason) }
    finally { setBusy(false) }
  }

  async function share(workspace: DesktopWorkspace, enabled: boolean) {
    if (!workspace.path || busy) return
    setBusy(true)
    try {
      await nativeRequest('share', {path: workspace.path, enabled})
      setWorkspaces(items => items.map(item => item.id === workspace.id ? {...item, shared: enabled} : item))
    } catch (reason) { report(reason) }
    finally { setBusy(false) }
  }

  async function pickFolder() {
    if (busy) return
    setBusy(true)
    try {
      if (await chooseDesktopFolder()) {
        const result = await desktopCall(native, 'workspaces', {})
        setWorkspaces(result.workspaces ?? [])
      }
    } catch (reason) { report(reason) }
    finally { setBusy(false) }
  }

  return <>
    <SettingsGroup>
      <SettingRow label="Clara Cloud">{status?.instance && <button type="button" className="chip"
        onClick={() => void nativeRequest('browser', {url: '/'}).catch(report)}>{status.instance}</button>}</SettingRow>
      <SettingRow label="显示菜单栏图标"><Switch label="显示菜单栏图标" visuallyHiddenLabel disabled={!status || busy}
        checked={!!status?.menuBar} onChange={event => void change({menuBar: event.target.checked})} /></SettingRow>
      <SettingRow label="关闭窗口后在后台运行"><Switch label="关闭窗口后在后台运行" visuallyHiddenLabel disabled={!status || busy}
        checked={!!status?.background} onChange={event => void change({background: event.target.checked})} /></SettingRow>
    </SettingsGroup>
    <SettingsGroup title="允许从网页使用的文件夹" actions={<button className="chip" type="button" disabled={busy}
      onClick={() => void pickFolder()}>添加文件夹</button>}>
      {workspaces.map(workspace => <SettingRow key={workspace.id} label={workspace.name} description={workspace.path}>
        <Switch label={`共享 ${workspace.name}`} visuallyHiddenLabel disabled={busy}
          checked={workspace.shared === true} onChange={event => void share(workspace, event.target.checked)} />
      </SettingRow>)}
    </SettingsGroup>
  </>
}
