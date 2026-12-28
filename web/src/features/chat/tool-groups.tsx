import { useId, useState } from 'react'
import type { Conversation } from '../../rpc/cloud/v1/conversations_pb'
import { api } from '../../shared/api/api'
import type { ErrorHandler } from '../../shared/errors/error-handler'
import { t } from '../../shared/i18n'
import { usePreferences } from '../../shared/preferences/preferences-context'
import { Dialog } from '../../shared/ui/dialog'
import { Switch } from '../../shared/ui/form-controls'
import { SettingRow, SettingsDisclosure, SettingsGroup } from '../../shared/ui/forms/settings-components'
import './tool-groups.css'

const groups = [
  'codemode', 'coding', 'terminal', 'subagent', 'context', 'instructions', 'mcp', 'model',
  'plan', 'questions', 'document', 'knowledge', 'trash', 'web', 'calendar', 'media', 'messages',
  'session', 'project', 'agent_to_agent', 'review', 'runtime',
] as const
const personal = new Set<string>(['agent_to_agent', 'project', 'session', 'review'])

export function GlobalToolGroups({ report }: { report: ErrorHandler }) {
  const { appearance, setAppearance, composer, composerSaving, setComposer, ready } = usePreferences()
  const expandId = useId()
  const global = composer.toolGroups
  return <SettingsGroup>
    <SettingRow label={t('settings.expandExecution')} controlId={expandId}>
      <Switch id={expandId} label={t('settings.expandExecution')} visuallyHiddenLabel
        checked={appearance.expandExecution === true} disabled={!ready}
        onChange={event => setAppearance({ ...appearance, expandExecution: event.currentTarget.checked })} />
    </SettingRow>
    <SettingsDisclosure title={t('settings.toolGroups')}>
      {groups.map(name => {
        const label = t(`settings.group.${name}`)
        return <SettingRow key={name} label={label}>
          <Switch label={label} visuallyHiddenLabel checked={global[name] !== false}
            disabled={!ready || composerSaving}
            onChange={event => void setComposer({ toolGroups: { ...global, [name]: event.currentTarget.checked } }).catch(report)} />
        </SettingRow>
      })}
    </SettingsDisclosure>
  </SettingsGroup>
}

function overrides(chat: Conversation) {
  const values = chat.meta?.toolGroups
  return values && typeof values === 'object' && !Array.isArray(values) ? values : {}
}

export function SessionToolGroups({ chat, close, report }: {
  chat: Conversation; close: () => void; report: ErrorHandler
}) {
  const { composer, ready } = usePreferences()
  const [selected, setSelected] = useState(() => overrides(chat))
  const [saving, setSaving] = useState(false)
  async function change(name: string, choice: boolean | null) {
    setSaving(true)
    try {
      const result = await api.updateConversation({ id: chat.id, metaPatch: { toolGroups: { [name]: choice } } })
      setSelected(overrides(result.conversation!))
    } catch (reason) {
      report(reason)
    } finally {
      setSaving(false)
    }
  }

  return <Dialog title={t('settings.sessionToolGroups')} close={close} className="session-tool-groups">
    <SettingsGroup>
      {groups.map(name => {
        if (!chat.clara && personal.has(name) || chat.clara && (name === 'questions' || name === 'runtime')) return null
        const label = t(`settings.group.${name}`)
        const inherited = composer.toolGroups[name] === false ? t('settings.off') : t('settings.on')
        const choices = [[null, t('settings.followGlobal', { value: inherited })], [true, t('settings.on')], [false, t('settings.off')]] as const
        return <SettingRow key={name} label={label}>
          <div className="segments" role="group" aria-label={label}>
            {choices.map(([choice, text]) => <button type="button" key={String(choice)}
              disabled={!ready || saving} aria-pressed={(selected[name] ?? null) === choice}
              onClick={() => void change(name, choice)}>{text}</button>)}
          </div>
        </SettingRow>
      })}
    </SettingsGroup>
  </Dialog>
}
