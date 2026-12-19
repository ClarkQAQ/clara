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
  kind: '密钥' | '请求头'
  draft: CredentialDraft
  storedValue?: string
  status?: string
  change: (value: CredentialDraft) => void
  remove: () => void
}) {
  const [editing, setEditing] = useState(!draft.stored)
  const label = kind + (draft.name ? ' ' + draft.name : '')
  const editableName = editing && (kind === '密钥' || !draft.stored)
  return <div className="credential-line">
    {editableName ?
      <input aria-label={kind + '名称'} placeholder={kind === '密钥' ? '名称' : 'Authorization'}
        required maxLength={kind === '密钥' ? 120 : undefined} value={draft.name}
        onChange={event => change({...draft, name: event.target.value})} /> :
      <span className="credential-name" title={draft.name}>{draft.name}</span>}
    <input className="credential-value" aria-label={kind + '值'} type="text" readOnly={!editing}
      value={draft.value ?? storedValue ?? ''} spellCheck={false} autoComplete="off"
      placeholder={status || (editing ? kind + '值' : '未设置')}
      onFocus={event => { if (!editing) event.currentTarget.select() }}
      onChange={event => change({...draft, value: event.target.value,
        enabled: kind === '密钥' && event.target.value === '' ? false : draft.enabled})} />
    <div className="credential-actions">
      {kind === '密钥' && <Switch label={'启用' + label} visuallyHiddenLabel checked={!!draft.enabled}
        onChange={event => change({...draft, enabled: event.target.checked})} />}
      <TooltipButton className="icon" label={(editing ? '完成编辑' : '编辑') + label}
        disabled={editing && !draft.name.trim()} onClick={() => setEditing(!editing)}>{editing ? <Check /> : <Pencil />}</TooltipButton>
      <TooltipButton className="icon danger" label={'移除' + label} onClick={remove}><Trash2 /></TooltipButton>
    </div>
  </div>
}
