import { useErrorMessage } from '../../../shared/errors/use-error-message'
import { t } from '../../../shared/i18n'
import { create } from '@bufbuild/protobuf'
import { RotateCcw } from 'lucide-react'
import { useId, useRef, useState } from 'react'
import { AppearanceSettingsSchema, type AppearanceProfile, type AppearanceSettings } from '../../../rpc/cloud/v1/preferences_pb'
import { DisplayError } from '../../../shared/errors/errors'
import { activeProfile, defaultAppearance } from '../../../shared/preferences/appearance'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import { Switch } from '../../../shared/ui/form-controls'
import { SettingRow, SettingsGroup } from '../../../shared/ui/forms/settings-components'
import { Segments } from './appearance-controls'
import { importTheme } from './theme-file'
import { ThemeSettings } from './theme-settings'

export function Appearance() {
  const { appearance, setAppearance, mode, ready } = usePreferences()
  const id = useId()
  const [editing, setEditing] = useState<'light' | 'dark'>(mode)
  const [issue, setIssue] = useErrorMessage()
  const upload = useRef<HTMLInputElement>(null)
  const target = appearance.separateModes ? editing : mode
  const profile = activeProfile(appearance, target)
  function change(values: Partial<AppearanceSettings>) {
    setAppearance(create(AppearanceSettingsSchema, { ...appearance, ...values }))
  }
  function applyTheme(theme: AppearanceSettings) {
    setAppearance({ ...theme, expandExecution: appearance.expandExecution })
    setIssue(undefined)
  }
  function patch(values: Partial<AppearanceProfile>) {
    const key = appearance.separateModes ? target : 'shared'
    change({ [key]: { ...profile, ...values } })
  }
  function separate(enabled: boolean) {
    if (enabled) {
      change({
        separateModes: true,
        separateInitialized: true,
        ...(!appearance.separateInitialized ? { light: { ...profile }, dark: { ...profile } } : {}),
      })
      setEditing(mode)
    } else change({ separateModes: false, shared: { ...activeProfile(appearance, mode) } })
  }
  return (
    <fieldset className="appearance-settings" disabled={!ready}>
      <ThemeSettings appearance={appearance} target={target} setEditing={setEditing}
        profile={profile} patch={patch} change={change} separate={separate} upload={() => upload.current?.click()} />

      <SettingsGroup title={t('settings.fontAndContrast')}>
        {([
          ['interfaceSize', t('settings.interfaceSize'), 12, 20],
          ['contentSize', t('settings.contentSize'), 12, 24],
          ['codeSize', t('settings.codeSize'), 10, 20],
        ] as const).map(([key, label, min, max]) => (
          <SettingRow key={key} label={label} controlId={`${id}-${key}`}>
            <span className="number-field">
              <input
                id={`${id}-${key}`}
                type="number"
                min={min}
                max={max}
                step={1}
                value={profile[key]}
                onChange={(event) => {
                  const value = event.target.valueAsNumber
                  if (Number.isInteger(value) && value >= min && value <= max) patch({ [key]: value })
                }}
              />
              <span>px</span>
            </span>
          </SettingRow>
        ))}
        <SettingRow label={t('settings.contrast')} controlId={id + '-contrast'}>
          <span className="contrast-control">
            <input
              id={id + '-contrast'}
              type="range"
              min={0}
              max={100}
              step={1}
              value={profile.contrast}
              onChange={(event) => patch({ contrast: Number(event.target.value) })}
            />
            <output>{profile.contrast}</output>
          </span>
        </SettingRow>
      </SettingsGroup>

      <SettingsGroup title={t('settings.display')}>
        <SettingRow label={t('settings.reducedMotion')}>
          <Segments
            label={t('settings.reducedMotion')}
            value={appearance.reducedMotion}
            options={[
              ['system', t('settings.system')],
              ['on', t('settings.on')],
              ['off', t('settings.off')],
            ]}
            change={(reducedMotion) => change({ reducedMotion })}
          />
        </SettingRow>
        <SettingRow label={t('settings.punctuation')} controlId={id + '-punctuation'}>
          <Switch
            id={id + '-punctuation'}
            label={t('settings.punctuation')}
            visuallyHiddenLabel
            checked={appearance.smartPunctuation}
            onChange={(event) => change({ smartPunctuation: event.target.checked })}
          />
        </SettingRow>
        <SettingRow label={t('settings.fullWidth')} controlId={id + '-width'}>
          <Switch
            id={id + '-width'}
            label={t('settings.fullWidth')}
            visuallyHiddenLabel
            checked={appearance.fullWidth}
            onChange={(event) => change({ fullWidth: event.target.checked })}
          />
        </SettingRow>
        <SettingRow label={t('settings.diff')}>
          <Segments
            label={t('settings.diff')}
            value={appearance.diffStyle}
            options={[
              ['color', t('settings.color')],
              ['sign', '+/−'],
            ]}
            change={(diffStyle) => change({ diffStyle })}
          />
        </SettingRow>
      </SettingsGroup>
      <button
        type="button"
        className="plain appearance-reset"
        onClick={() => applyTheme(defaultAppearance())}
      >
        <RotateCcw />
        {t('settings.resetAppearance')}
      </button>
      {issue && (
        <p className="error" role="alert">
          {issue}
        </p>
      )}
      <input
        ref={upload}
        type="file"
        accept=".json,application/json"
        hidden
        aria-label={t('settings.profile')}
        onChange={async (event) => {
          const file = event.target.files?.[0]
          event.target.value = ''
          if (!file) return
          try {
            applyTheme(await importTheme(file))
          } catch (reason) {
            setIssue(reason instanceof DisplayError ? reason : new DisplayError(() => t('settings.importError')))
          }
        }}
      />
    </fieldset>
  )
}
