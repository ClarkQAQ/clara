import { Switch } from '../../../shared/ui/form-controls'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import { SettingRow, SettingsGroup } from '../../../shared/ui/forms/settings-components'

const composerSwitches = [
  ['showContextUsage', '显示上下文用量'],
  ['defaultPlanMode', '新聊天默认启用计划模式'],
  ['disablePlanModeOnApproval', '开始执行计划时关闭计划模式'],
  ['showUltraMode', '显示 Ultra 模式'],
  ['showPersistentMode', '显示持续模式'],
] as const

export function ComposerSettings({report}: {report: (reason: unknown) => void}) {
  const {composer, setComposer, composerSaving, ready} = usePreferences()
  return <SettingsGroup title="编辑器">
    <SettingRow label="后续消息处理方式" description="按 Alt+Enter 或按住 Alt 点击发送，可切换本条消息的处理方式。">
      <div className="segments" role="group" aria-label="后续消息处理方式">
        {([['queue', '排队'], ['steer', '引导']] as const).map(([mode, label]) => <button type="button" key={mode}
          aria-pressed={composer.followupMode === mode} disabled={!ready || composerSaving}
          onClick={() => void setComposer({followupMode: mode}).catch(report)}>{label}</button>)}
      </div>
    </SettingRow>
    {composerSwitches.map(([field, label]) => <SettingRow key={field} label={label}>
      <Switch label={label} visuallyHiddenLabel checked={composer[field] !== false}
        disabled={!ready || composerSaving} onChange={event => void setComposer({[field]: event.currentTarget.checked}).catch(report)} />
    </SettingRow>)}
  </SettingsGroup>
}
