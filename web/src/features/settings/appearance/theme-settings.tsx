import { t } from '../../../shared/i18n'
import { useId } from 'react'
import type { AppearanceProfile, AppearanceSettings } from '../../../rpc/cloud/v1/preferences_pb'
import { accents, profileColors } from '../../../shared/preferences/appearance'
import { Switch } from '../../../shared/ui/form-controls'
import { SettingRow, SettingsGroup } from '../../../shared/ui/forms/settings-components'
import { CheckIcon, DownloadIcon, UploadIcon } from '../../../shared/ui/openai-icons'
import { TooltipButton } from '../../../shared/ui/tooltip'
import { claraBrandName } from '../../personal-agent/personal-agent-name'
import { ColorField, Segments } from './appearance-controls'
import { exportTheme } from './theme-file'

const accentLabels: Record<string, string> = {
  get gray() { return t('settings.gray') },
  get blue() { return t('settings.blue') },
  get yellow() { return t('settings.yellow') },
  get pink() { return t('settings.pink') },
  get lime() { return t('settings.lime') },
  get purple() { return t('settings.purple') },
}

export function ThemeSettings({ appearance, target, setEditing, profile, patch, change, separate, upload }: {
  appearance: AppearanceSettings
  target: 'light' | 'dark'
  setEditing: (mode: 'light' | 'dark') => void
  profile: AppearanceProfile
  patch: (values: Partial<AppearanceProfile>) => void
  change: (values: Partial<AppearanceSettings>) => void
  separate: (enabled: boolean) => void
  upload: () => void
}) {
  const id = useId()
  const colors = profileColors(profile, target)
  const accent = accents[profile.accent] ?? profile.accent
  return <>
    <SettingsGroup title={t('settings.preview')}>
      <div className="appearance-preview"
        style={{ background: colors.background, color: colors.foreground, fontSize: profile.interfaceSize }}>
        <div>
          {claraBrandName} <CheckIcon style={{ color: accent }} />
        </div>
        <p style={{ fontSize: profile.contentSize }}>{t('settings.sample')}</p>
        <code style={{ fontSize: profile.codeSize }}>{t('settings.codeSample')}</code>
      </div>
    </SettingsGroup>

    <SettingsGroup title={t('settings.colors')} actions={<>
      <TooltipButton type="button" className="icon" label={t('settings.export')} onClick={() => exportTheme(appearance)}><DownloadIcon /></TooltipButton>
      <TooltipButton type="button" className="icon" label={t('settings.import')} onClick={upload}><UploadIcon /></TooltipButton>
    </>}>
      <SettingRow label={t('settings.mode')}>
        <div className="theme-choices" role="group" aria-label={t('settings.mode')}>
          {([['system', t('settings.system')], ['light', t('settings.light')], ['dark', t('settings.dark')]] as const).map(([key, label]) => (
            <button
              type="button"
              className="theme-choice"
              key={key}
              data-sample={key}
              aria-pressed={appearance.mode === key}
              onClick={() => change({ mode: key })}
            >
              <span className="theme-miniature" aria-hidden="true">
                <i />
                <span>
                  <b />
                  <b />
                  <b />
                  <em />
                </span>
              </span>
              <small>{label}</small>
            </button>
          ))}
        </div>
      </SettingRow>
      <SettingRow label={t('settings.separate')} controlId={id + '-separate'}>
        <Switch
          id={id + '-separate'}
          label={t('settings.separate')}
          visuallyHiddenLabel
          checked={appearance.separateModes}
          onChange={(event) => separate(event.target.checked)}
        />
      </SettingRow>
      {appearance.separateModes && <SettingRow label={t('settings.editColors')}>
        <Segments
          label={t('settings.editColors')}
          value={target}
          options={[
            ['light', t('settings.light')],
            ['dark', t('settings.dark')],
          ]}
          change={(value) => setEditing(value as 'light' | 'dark')}
        />
      </SettingRow>}
      <SettingRow label={t('settings.theme')} controlId={id + '-preset'}>
        <select
          id={id + '-preset'}
          value={profile.preset}
          onChange={(event) =>
            patch({
              preset: event.target.value,
              lightBackground: '',
              lightForeground: '',
              darkBackground: '',
              darkForeground: '',
            })
          }
        >
          <option value="clara">{t('settings.default')}</option>
          <option value="neutral">{t('settings.neutral')}</option>
          <option value="paper">{t('settings.paper')}</option>
        </select>
      </SettingRow>
      <SettingRow label={t('settings.accent')} controlId={id + '-accent'}>
        <div className="appearance-controls">
          <span className="accent-sample" style={{ background: accent }} aria-hidden="true" />
          <select
            id={id + '-accent'}
            value={Object.hasOwn(accents, profile.accent) ? profile.accent : 'custom'}
            onChange={(event) =>
              patch({ accent: event.target.value === 'custom' ? '#9d527a' : event.target.value })
            }
          >
            {Object.entries(accentLabels).map(([key, label]) => (
              <option key={key} value={key}>
                {label}
              </option>
            ))}
            <option value="custom">{t('settings.custom')}</option>
          </select>
          {!Object.hasOwn(accents, profile.accent) && (
            <ColorField label={t('settings.accent')} value={profile.accent} change={(accent) => patch({ accent })} />
          )}
        </div>
      </SettingRow>
      <SettingRow label={t('settings.background')}>
        <ColorField
          key={target + 'background' + profile.preset}
          label={t('settings.background')}
          value={colors.background}
          change={(value) => patch({ [target + 'Background']: value })}
          reset={() => patch({ [target + 'Background']: '' })}
        />
      </SettingRow>
      <SettingRow label={t('settings.foreground')}>
        <ColorField
          key={target + 'foreground' + profile.preset}
          label={t('settings.foreground')}
          value={colors.foreground}
          change={(value) => patch({ [target + 'Foreground']: value })}
          reset={() => patch({ [target + 'Foreground']: '' })}
        />
      </SettingRow>
    </SettingsGroup>
  </>
}
