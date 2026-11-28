import { useId, useRef, useState } from 'react'
import { create, toJson } from '@bufbuild/protobuf'
import { RotateCcw } from 'lucide-react'
import { DisplayError, errorMessage } from './errors'
import { Switch } from './form-controls'
import { CheckIcon, DownloadIcon, UploadIcon } from './openai-icons'
import { claraBrandName } from './personal-agent-name'
import { SettingRow, SettingsGroup } from './settings-components'
import { TooltipButton } from './tooltip'
import {
  AppearanceSettingsSchema,
  type AppearanceProfile,
  type AppearanceSettings,
} from './rpc/clara/v1/preferences_pb'
import {
  accents,
  activeProfile,
  defaultAppearance,
  hexColor,
  parseAppearance,
  profileColors,
  usePreferences,
} from './preferences'

const accentLabels: Record<string, string> = {
  gray: '银灰',
  blue: '天蓝',
  yellow: '金黄',
  pink: '桃粉',
  lime: '青柠',
  purple: '紫色',
}
function ColorField({
  label,
  value,
  change,
  reset,
}: {
  label: string
  value: string
  change: (value: string) => void
  reset?: () => void
}) {
  const [draft, setDraft] = useState<string>()
  const shown = draft ?? value
  return (
    <div className="color-field">
      <input
        type="color"
        aria-label={label + '取色'}
        value={value}
        onChange={(event) => {
          setDraft(undefined)
          change(event.target.value)
        }}
      />
      <input
        aria-label={label + '十六进制'}
        spellCheck={false}
        value={shown}
        maxLength={7}
        aria-invalid={!hexColor.test(shown)}
        onChange={(event) => {
          const text = event.target.value
          setDraft(text)
          if (hexColor.test(text)) change(text)
        }}
        onBlur={() => setDraft(undefined)}
      />
      {reset && (
        <button
          type="button"
          aria-label={'重置' + label}
          title={'重置' + label}
          onClick={() => {
            setDraft(undefined)
            reset()
          }}
        >
          <RotateCcw />
        </button>
      )}
    </div>
  )
}
function Segments({
  label,
  value,
  options,
  change,
}: {
  label: string
  value: string
  options: [string, string][]
  change: (value: string) => void
}) {
  return (
    <div className="segments" role="group" aria-label={label}>
      {options.map(([key, text]) => (
        <button type="button" key={key} aria-pressed={value === key} onClick={() => change(key)}>
          {text}
        </button>
      ))}
    </div>
  )
}

export function Appearance() {
  const { appearance: a, setAppearance, mode, ready } = usePreferences()
  const id = useId()
  const [editing, setEditing] = useState<'light' | 'dark'>(mode)
  const [issue, setIssue] = useState('')
  const upload = useRef<HTMLInputElement>(null)
  const target = a.separateModes ? editing : mode
  const profile = activeProfile(a, target)
  const colors = profileColors(profile, target)
  const accent = accents[profile.accent] ?? profile.accent
  function change(values: Partial<AppearanceSettings>) {
    setAppearance(create(AppearanceSettingsSchema, { ...a, ...values }))
  }
  function patch(values: Partial<AppearanceProfile>) {
    const key = a.separateModes ? target : 'shared'
    change({ [key]: { ...profile, ...values } })
  }
  function separate(enabled: boolean) {
    if (enabled) {
      change({
        separateModes: true,
        separateInitialized: true,
        ...(!a.separateInitialized ? { light: { ...profile }, dark: { ...profile } } : {}),
      })
      setEditing(mode)
    } else change({ separateModes: false, shared: { ...activeProfile(a, mode) } })
  }
  function exportTheme() {
    const url = URL.createObjectURL(
      new Blob([JSON.stringify({ version: 1, appearance: toJson(AppearanceSettingsSchema, a) }, null, 2)], {
        type: 'application/json',
      }),
    )
    const link = document.createElement('a')
    link.href = url
    link.download = 'clara-appearance.json'
    link.click()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  }
  return (
    <fieldset className="appearance-settings" disabled={!ready}>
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
        <TooltipButton type="button" className="icon" label="导出外观" onClick={exportTheme}><DownloadIcon /></TooltipButton>
        <TooltipButton type="button" className="icon" label="导入外观" onClick={() => upload.current?.click()}><UploadIcon /></TooltipButton>
      </>}>
        <SettingRow label="模式">
          <div className="theme-choices" role="group" aria-label="模式">
            {([['system', '系统'], ['light', '浅色'], ['dark', '深色']] as const).map(([key, label]) => (
              <button
                type="button"
                className="theme-choice"
                key={key}
                data-sample={key}
                aria-pressed={a.mode === key}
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
            checked={a.separateModes}
            onChange={(event) => separate(event.target.checked)}
          />
        </SettingRow>
        {a.separateModes && <SettingRow label="编辑配色">
          <Segments
            label="编辑配色"
            value={editing}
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
            value={a.reducedMotion}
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
            checked={a.smartPunctuation}
            onChange={(event) => change({ smartPunctuation: event.target.checked })}
          />
        </SettingRow>
        <SettingRow label="页面全宽显示" controlId={id + '-width'}>
          <Switch
            id={id + '-width'}
            label="页面全宽显示"
            visuallyHiddenLabel
            checked={a.fullWidth}
            onChange={(event) => change({ fullWidth: event.target.checked })}
          />
        </SettingRow>
        <SettingRow label="差异标记">
          <Segments
            label="差异标记"
            value={a.diffStyle}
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
            if (file.size > 65536) throw new DisplayError('外观配置文件不能超过 64 KB')
            const data = JSON.parse(await file.text())
            if (
              data.version !== 1 ||
              Object.keys(data).some((key) => !['version', 'appearance'].includes(key))
            )
              throw new DisplayError('不支持的外观配置版本或格式')
            setAppearance(parseAppearance(data.appearance))
            setIssue('')
          } catch (reason) {
            setIssue(reason instanceof DisplayError ? errorMessage(reason) : '无法导入外观配置')
          }
        }}
      />
    </fieldset>
  )
}
