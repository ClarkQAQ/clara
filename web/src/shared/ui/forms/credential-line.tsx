import { t } from '../../i18n'
import { useState } from 'react'
import { Check, Pencil, Trash2 } from 'lucide-react'
import { Switch } from '../form-controls'
import { TooltipButton } from '../tooltip'

export type CredentialDraft = {
  name: string
  value?: string
  enabled?: boolean
  stored: boolean
}

export function CredentialLine({kind, draft, storedValue, status, change, remove}: {
  kind: 'key' | 'header'
  draft: CredentialDraft
  storedValue?: string
  status?: string
  change: (value: CredentialDraft) => void
  remove: () => void
}) {
  const [editing, setEditing] = useState(!draft.stored)
  const isKey = kind === 'key'
  const valueLabel = isKey ? t('shared.keyValue') : t('shared.headerValue')
  const label = (isKey ? t('shared.key') : t('shared.header')) + (draft.name ? ' ' + draft.name : '')
  const editableName = editing && (isKey || !draft.stored)
  return <div className="credential-line">
    {editableName ?
      <input aria-label={isKey ? t('connections.keyName') : t('shared.headerName')} placeholder={isKey ? t('common.name') : 'Authorization'}
        required maxLength={isKey ? 120 : undefined} value={draft.name}
        onChange={event => change({...draft, name: event.target.value})} /> :
      <span className="credential-name" title={draft.name}>{draft.name}</span>}
    <input className="credential-value" aria-label={valueLabel} type="text" readOnly={!editing}
      value={draft.value ?? storedValue ?? ''} spellCheck={false} autoComplete="off"
      placeholder={status || (editing ? valueLabel : t('shared.unset'))}
      onFocus={event => { if (!editing) event.currentTarget.select() }}
      onChange={event => change({...draft, value: event.target.value,
        enabled: isKey && event.target.value === '' ? false : draft.enabled})} />
    <div className="credential-actions">
      {isKey && <Switch label={t('shared.enable', { label })} visuallyHiddenLabel checked={!!draft.enabled}
        onChange={event => change({...draft, enabled: event.target.checked})} />}
      <TooltipButton className="icon" label={editing ? t('shared.finishEditing', { label }) : t('common.editField', { field: label })}
        disabled={editing && !draft.name.trim()} onClick={() => setEditing(!editing)}>{editing ? <Check /> : <Pencil />}</TooltipButton>
      <TooltipButton className="icon danger" label={t('shared.removeItem', { label })} onClick={remove}><Trash2 /></TooltipButton>
    </div>
  </div>
}
