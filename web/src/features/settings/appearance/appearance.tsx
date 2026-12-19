import { create } from '@bufbuild/protobuf'
import { RotateCcw } from 'lucide-react'
import { useId, useRef, useState } from 'react'
import { AppearanceSettingsSchema, type AppearanceProfile, type AppearanceSettings } from '../../../rpc/cloud/v1/preferences_pb'
import { DisplayError, errorMessage } from '../../../shared/errors/errors'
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
  const [issue, setIssue] = useState('')
  const upload = useRef<HTMLInputElement>(null)
  const target = appearance.separateModes ? editing : mode
  const profile = activeProfile(appearance, target)
  function change(values: Partial<AppearanceSettings>) {
    setAppearance(create(AppearanceSettingsSchema, { ...appearance, ...values }))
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

      <SettingsGroup title="字号与对比度">
        {([
          ['interfaceSize', '界面字号', 12, 20],
          ['contentSize', '内容字体大小', 12, 24],
          ['codeSize', '代码字体大小', 10, 20],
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
        <SettingRow label="对比度" controlId={id + '-contrast'}>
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

      <SettingsGroup title="显示与动效">
        <SettingRow label="减少动态效果">
          <Segments
            label="减少动态效果"
            value={appearance.reducedMotion}
            options={[
              ['system', '系统'],
              ['on', '开启'],
              ['off', '关闭'],
            ]}
            change={(reducedMotion) => change({ reducedMotion })}
          />
        </SettingRow>
        <SettingRow label="智能标点" controlId={id + '-punctuation'}>
          <Switch
            id={id + '-punctuation'}
            label="智能标点"
            visuallyHiddenLabel
            checked={appearance.smartPunctuation}
            onChange={(event) => change({ smartPunctuation: event.target.checked })}
          />
        </SettingRow>
        <SettingRow label="页面全宽显示" controlId={id + '-width'}>
          <Switch
            id={id + '-width'}
            label="页面全宽显示"
            visuallyHiddenLabel
            checked={appearance.fullWidth}
            onChange={(event) => change({ fullWidth: event.target.checked })}
          />
        </SettingRow>
        <SettingRow label="差异标记">
          <Segments
            label="差异标记"
            value={appearance.diffStyle}
            options={[
              ['color', '颜色'],
              ['sign', '+/−'],
            ]}
            change={(diffStyle) => change({ diffStyle })}
          />
        </SettingRow>
      </SettingsGroup>
      <button
        type="button"
        className="plain appearance-reset"
        onClick={() => {
          setAppearance(defaultAppearance())
          setIssue('')
        }}
      >
        <RotateCcw />
        恢复默认外观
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
        aria-label="外观配置文件"
        onChange={async (event) => {
          const file = event.target.files?.[0]
          event.target.value = ''
          if (!file) return
          try {
            setAppearance(await importTheme(file))
            setIssue('')
          } catch (reason) {
            setIssue(reason instanceof DisplayError ? errorMessage(reason) : '无法导入外观配置')
          }
        }}
      />
    </fieldset>
  )
}
