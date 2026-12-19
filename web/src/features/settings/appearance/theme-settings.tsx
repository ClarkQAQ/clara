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
  gray: '银灰',
  blue: '天蓝',
  yellow: '金黄',
  pink: '桃粉',
  lime: '青柠',
  purple: '紫色',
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
    <SettingsGroup title="外观预览">
      <div className="appearance-preview"
        style={{ background: colors.background, color: colors.foreground, fontSize: profile.interfaceSize }}>
        <div>
          {claraBrandName} <CheckIcon style={{ color: accent }} />
        </div>
        <p style={{ fontSize: profile.contentSize }}>留一点空间，让每一段文字更容易阅读。</p>
        <code style={{ fontSize: profile.codeSize }}>const hello = '你好'</code>
      </div>
    </SettingsGroup>

    <SettingsGroup title="主题与配色" actions={<>
      <TooltipButton type="button" className="icon" label="导出外观" onClick={() => exportTheme(appearance)}><DownloadIcon /></TooltipButton>
      <TooltipButton type="button" className="icon" label="导入外观" onClick={upload}><UploadIcon /></TooltipButton>
    </>}>
      <SettingRow label="模式">
        <div className="theme-choices" role="group" aria-label="模式">
          {([['system', '系统'], ['light', '浅色'], ['dark', '深色']] as const).map(([key, label]) => (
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
      <SettingRow label="分别设置浅色和深色模式" controlId={id + '-separate'}>
        <Switch
          id={id + '-separate'}
          label="分别设置浅色和深色模式"
          visuallyHiddenLabel
          checked={appearance.separateModes}
          onChange={(event) => separate(event.target.checked)}
        />
      </SettingRow>
      {appearance.separateModes && <SettingRow label="编辑配色">
        <Segments
          label="编辑配色"
          value={target}
          options={[
            ['light', '浅色'],
            ['dark', '深色'],
          ]}
          change={(value) => setEditing(value as 'light' | 'dark')}
        />
      </SettingRow>}
      <SettingRow label="主题" controlId={id + '-preset'}>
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
          <option value="clara">默认</option>
          <option value="neutral">中性灰</option>
          <option value="paper">暖纸</option>
        </select>
      </SettingRow>
      <SettingRow label="强调色" controlId={id + '-accent'}>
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
            <option value="custom">自定义</option>
          </select>
          {!Object.hasOwn(accents, profile.accent) && (
            <ColorField label="强调色" value={profile.accent} change={(accent) => patch({ accent })} />
          )}
        </div>
      </SettingRow>
      <SettingRow label="背景">
        <ColorField
          key={target + 'background' + profile.preset}
          label="背景"
          value={colors.background}
          change={(value) => patch({ [target + 'Background']: value })}
          reset={() => patch({ [target + 'Background']: '' })}
        />
      </SettingRow>
      <SettingRow label="前景">
        <ColorField
          key={target + 'foreground' + profile.preset}
          label="前景"
          value={colors.foreground}
          change={(value) => patch({ [target + 'Foreground']: value })}
          reset={() => patch({ [target + 'Foreground']: '' })}
        />
      </SettingRow>
    </SettingsGroup>
  </>
}
