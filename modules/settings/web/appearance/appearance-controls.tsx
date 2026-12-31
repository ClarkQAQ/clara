import { t } from '../../../../web/src/shared/i18n'
import { RotateCcw } from 'lucide-react'
import { useState } from 'react'
import { hexColor } from '../../../../web/src/shared/preferences/appearance'

export function ColorField({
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
        aria-label={t('settings.pickColor', { label })}
        value={value}
        onChange={(event) => {
          setDraft(undefined)
          change(event.target.value)
        }}
      />
      <input
        aria-label={t('settings.hex', { label })}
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
          aria-label={t('settings.reset', { label })}
          title={t('settings.reset', { label })}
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
export function Segments({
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
