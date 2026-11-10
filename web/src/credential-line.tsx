import { useEffect, useRef, useState } from 'react'
import { Check, Eye, EyeOff, Pencil, Trash2 } from 'lucide-react'
import { Switch } from './form-controls'
import { message } from './panels'

export type CredentialDraft = {
  name: string
  value?: string
  enabled?: boolean
  stored: boolean
}

export function CredentialLine({kind,draft,change,remove,reveal,lockedName=false}: {
  kind:'密钥'|'Header';draft:CredentialDraft;change:(value:CredentialDraft)=>void;remove:()=>void
  reveal?:(signal:AbortSignal)=>Promise<string>;lockedName?:boolean
}) {
  const [editing,setEditing]=useState(!draft.stored)
  const [visible,setVisible]=useState(false)
  const [storedValue,setStoredValue]=useState<string>()
  const [loading,setLoading]=useState(false)
  const [error,setError]=useState('')
  const pending=useRef<AbortController>(null)
  useEffect(()=>()=>pending.current?.abort(),[])
  const label=kind+(draft.name?' '+draft.name:'')
  const hasValue=draft.value===undefined?!!reveal:!!draft.value
  function hide() {
    setVisible(false)
    setStoredValue(undefined)
  }
  async function toggleVisibility() {
    if (visible) {hide();return}
    if (draft.value!==undefined || !reveal) {setVisible(true);return}
    const request=new AbortController()
    pending.current=request
    setLoading(true)
    setError('')
    try {
      const value=await reveal(request.signal)
      if(!request.signal.aborted) {setStoredValue(value);setVisible(true)}
    } catch (reason) {
      if(!request.signal.aborted)setError(message(reason))
    } finally {
      if(!request.signal.aborted)setLoading(false)
    }
  }
  return <div className="credential-item">
    <div className="credential-line">
      {editing?
        <input aria-label={kind+'名称'} placeholder={kind==='密钥'?'名称':'Authorization'} value={draft.name} maxLength={kind==='密钥'?120:undefined}
          readOnly={lockedName} required onChange={event=>change({...draft,name:event.target.value})} />:
        <span className="credential-name" title={draft.name}>{draft.name}</span>}
      {editing?
        <input aria-label={kind+'值'} type={visible?'text':'password'} value={draft.value??storedValue??''} spellCheck={false} autoComplete="off"
          placeholder={reveal?'已保存，留空保留':'输入'+kind+'值'}
          onChange={event=>change({...draft,value:event.target.value,enabled:kind==='密钥' && event.target.value===''?false:draft.enabled})} />:
        <input className="credential-preview" data-visible={visible}
          aria-label={visible?'已保存的'+kind+'值':hasValue?'值已隐藏':'尚未设置'} tabIndex={visible?0:-1}
          type="text" value={visible?(draft.value??storedValue??''):(hasValue?'••••••••':'未设置')} readOnly spellCheck={false}
          onFocus={event=>{if(visible)event.currentTarget.select()}} />}
      <div className="credential-actions">
        {kind==='密钥' && <Switch label={'启用'+label} visuallyHiddenLabel checked={!!draft.enabled} onChange={event=>change({...draft,enabled:event.target.checked})} />}
        <button type="button" className="icon" aria-label={(visible?'隐藏':'显示')+label} title={visible?'隐藏值':'显示值'} disabled={loading || (!hasValue && !editing)}
          onClick={()=>void toggleVisibility()}>{visible?<EyeOff />:<Eye />}</button>
        <button type="button" className="icon" aria-label={(editing?'完成编辑':'编辑')+label} title={editing?'完成编辑':'编辑'}
          disabled={loading || (editing && !draft.name.trim())} onClick={()=>{hide();setEditing(!editing)}}>{editing?<Check />:<Pencil />}</button>
        <button type="button" className="icon danger" aria-label={'移除'+label} title="移除" onClick={remove}><Trash2 /></button>
      </div>
    </div>
    {error && <small className="error" role="alert">{error}</small>}
  </div>
}
