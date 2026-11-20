import { useRef, useState } from 'react'
import { create, toJson } from '@bufbuild/protobuf'
import { RotateCcw } from 'lucide-react'
import { Switch } from './form-controls'
import { CheckIcon, DownloadIcon, UploadIcon } from './openai-icons'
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
  const [editing, setEditing] = useState<'light' | 'dark'>(mode)
  const [issue, setIssue] = useState('')
  const upload = useRef<HTMLInputElement>(null)
  const target = a.separateModes ? editing : mode
  const profile = activeProfile(a, target)
  const colors = profileColors(profile, target)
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
      <h2>视觉风格</h2>
      <div className="setting-group">
        <div className="setting-row">
          <span>模式</span>
          <div className="theme-choices">
            {(['system', 'light', 'dark'] as const).map((key, index) => (
              <button
                type="button"
                className="theme-choice"
                key={key}
                data-sample={key}
                aria-label={['系统', '浅色', '深色'][index]}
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
                <small>{['系统', '浅色', '深色'][index]}</small>
              </button>
            ))}
          </div>
        </div>
      </div>
      {a.separateModes && (
        <div className="appearance-edit-mode">
          <span>编辑配色</span>
          <Segments
            label="编辑配色"
            value={editing}
            options={[
              ['light', '浅色'],
              ['dark', '深色'],
            ]}
            change={(value) => setEditing(value as 'light' | 'dark')}
          />
        </div>
      )}
      <div className="setting-group appearance-theme">
        <div className="setting-row">
          <label htmlFor="appearance-preset">主题</label>
          <div className="appearance-controls">
            <button
              type="button"
              className="icon"
              aria-label="导出外观"
              title="导出外观"
              onClick={exportTheme}
            >
              <DownloadIcon />
            </button>
            <button
              type="button"
              className="icon"
              aria-label="导入外观"
              title="导入外观"
              onClick={() => upload.current?.click()}
            >
              <UploadIcon />
            </button>
            <select
              id="appearance-preset"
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
              <option value="clara">Clara</option>
              <option value="neutral">中性灰</option>
              <option value="paper">暖纸</option>
            </select>
          </div>
        </div>
        <div className="setting-row">
          <span>强调色</span>
          <div className="appearance-controls accent-control">
            <span
              className="accent-sample"
              style={{ background: accents[profile.accent] ?? profile.accent }}
            />
            <select
              aria-label="强调色"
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
        </div>
        <div className="setting-row">
          <span>背景</span>
          <ColorField
            key={target + 'background' + profile.preset}
            label="背景"
            value={colors.background}
            change={(value) => patch({ [target + 'Background']: value })}
            reset={() => patch({ [target + 'Background']: '' })}
          />
        </div>
        <div className="setting-row">
          <span>前景</span>
          <ColorField
            key={target + 'foreground' + profile.preset}
            label="前景"
            value={colors.foreground}
            change={(value) => patch({ [target + 'Foreground']: value })}
            reset={() => patch({ [target + 'Foreground']: '' })}
          />
        </div>
      </div>
      <details className="appearance-advanced" open>
        <summary>高级</summary>
        <div className="setting-group">
          {(
            [
              ['interfaceSize', '界面字号', '调整导航、菜单和控件的基础字号', 12, 20],
              ['contentSize', '内容字体大小', '调整聊天和计划正文的基础字号', 12, 24],
              ['codeSize', '代码字体大小', '调整代码块和工具输出的基础字号', 10, 20],
            ] as const
          ).map(([key, label, description, min, max]) => (
            <label key={key} className="setting-row">
              <span>
                {label}
                <small>{description}</small>
              </span>
              <span className="number-field">
                <input
                  type="number"
                  aria-label={label}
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
            </label>
          ))}
        </div>
        <div className="setting-group">
          <div className="setting-row">
            <span>
              减少动态效果<small>减少动画和逐字播放，或跟随系统设置</small>
            </span>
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
          </div>
          <div className="setting-row">
            <span>
              分别设置浅色和深色模式<small>分别选择各自的主题、颜色和字号</small>
            </span>
            <Switch
              label="分别设置浅色和深色模式"
              visuallyHiddenLabel
              checked={a.separateModes}
              onChange={(event) => separate(event.target.checked)}
            />
          </div>
        </div>
        <label className="setting-group setting-row contrast-row">
          <span>对比度</span>
          <span className="contrast-control">
            <input
              type="range"
              aria-label="对比度"
              min={0}
              max={100}
              step={1}
              value={profile.contrast}
              onChange={(event) => patch({ contrast: Number(event.target.value) })}
            />
            <output>{profile.contrast}</output>
          </span>
        </label>
        <div className="setting-group">
          <div className="setting-row">
            <span>
              智能标点<small>为新键入的自然语言设置引号、破折号、省略号、箭头和数学符号</small>
            </span>
            <Switch
              label="智能标点"
              visuallyHiddenLabel
              checked={a.smartPunctuation}
              onChange={(event) => change({ smartPunctuation: event.target.checked })}
            />
          </div>
          <div className="setting-row">
            <span>
              页面全宽显示<small>以全宽显示聊天内容，仅影响你的视图</small>
            </span>
            <Switch
              label="页面全宽显示"
              visuallyHiddenLabel
              checked={a.fullWidth}
              onChange={(event) => change({ fullWidth: event.target.checked })}
            />
          </div>
        </div>
        <div className="setting-group">
          <div className="setting-row">
            <span>
              差异标记<small>在 diff 和 patch 代码块中使用颜色或 +/− 标记</small>
            </span>
            <Segments
              label="差异标记"
              value={a.diffStyle}
              options={[
                ['color', '颜色'],
                ['sign', '+/−'],
              ]}
              change={(diffStyle) => change({ diffStyle })}
            />
          </div>
        </div>
      </details>
      <section
        className="appearance-preview"
        aria-label="外观预览"
        style={{ background: colors.background, color: colors.foreground, fontSize: profile.interfaceSize }}
      >
        <div>
          Clara <CheckIcon />
        </div>
        <p style={{ fontSize: profile.contentSize }}>留一点空间，让每一段文字更容易阅读。</p>
        <code style={{ fontSize: profile.codeSize }}>const hello = '你好，Clara'</code>
      </section>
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
            if (file.size > 65536) throw new Error('外观配置文件不能超过 64 KB')
            const data = JSON.parse(await file.text())
            if (
              data.version !== 1 ||
              Object.keys(data).some((key) => !['version', 'appearance'].includes(key))
            )
              throw new Error('不支持的外观配置版本或格式')
            setAppearance(parseAppearance(data.appearance))
            setIssue('')
          } catch (reason) {
            setIssue(reason instanceof Error ? reason.message : '无法导入外观配置')
          }
        }}
      />
    </fieldset>
  )
}
