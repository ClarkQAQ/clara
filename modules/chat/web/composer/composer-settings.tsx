import { useId } from 'react'
import { t } from '../../../../web/src/shared/i18n'
import { Switch } from '../../../../web/src/shared/ui/form-controls'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import { SettingRow, SettingsGroup } from '../../../../web/src/shared/ui/forms/settings-components'

const composerSwitches = [
  ['promptSuggestions', 'chat.composer.suggestions'],
  ['showContextUsage', 'chat.composer.showUsage'],
  ['defaultPlanMode', 'chat.composer.defaultPlan'],
  ['disablePlanModeOnApproval', 'chat.composer.disablePlan'],
  ['showSwarmMode', 'chat.composer.showSwarm'],
  ['showPersistentMode', 'chat.composer.showPersistent'],
] as const

export function ComposerSettings({report}: {report: (reason: unknown) => void}) {
  const {composer, setComposer, composerSaving, appearance, setAppearance, ready} = usePreferences()
  const expandId = useId()
  return <SettingsGroup title={t('chat.composer.settings')}>
    <SettingRow label={t('chat.composer.followUp')} description={t('chat.composer.followUpHint')}>
      <div className="segments" role="group" aria-label={t('chat.composer.followUp')}>
        {([['queue', t('chat.composer.queue')], ['steer', t('chat.composer.steer')]] as const).map(([mode, label]) => <button type="button" key={mode}
          aria-pressed={composer.followupMode === mode} disabled={!ready || composerSaving}
          onClick={() => void setComposer({followupMode: mode}).catch(report)}>{label}</button>)}
      </div>
    </SettingRow>
    {composerSwitches.map(([field, label]) => <SettingRow key={field} label={t(label)}>
      <Switch label={t(label)} visuallyHiddenLabel checked={composer[field] !== false}
        disabled={!ready || composerSaving} onChange={event => void setComposer({[field]: event.currentTarget.checked}).catch(report)} />
    </SettingRow>)}
    <SettingRow label={t('settings.expandExecution')} controlId={expandId}>
      <Switch id={expandId} label={t('settings.expandExecution')} visuallyHiddenLabel
        checked={appearance.expandExecution === true} disabled={!ready}
        onChange={event => setAppearance({...appearance, expandExecution: event.currentTarget.checked})} />
    </SettingRow>
  </SettingsGroup>
}
