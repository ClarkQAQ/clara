import { useState, type FormEvent, type ReactNode } from 'react'
import { Dialog } from '../dialog'
import { useErrorReporter } from '../../errors/error-provider'
import { isFormError } from '../../errors/errors'
import { message } from './panels'

export function EditDialog({title,close,save,children,submit='保存',className}: {
  title:string;close:()=>void;save:(data:FormData)=>Promise<unknown>;children:ReactNode;submit?:string;className?:string
}) {
  const [busy,setBusy]=useState(false)
  const [error,setError]=useState('')
  const report = useErrorReporter()
  async function action(event:FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy) return
    setBusy(true)
    setError('')
    try {
      await save(new FormData(event.currentTarget))
      close()
    } catch (reason) {
      if (isFormError(reason)) setError(message(reason))
      else report(reason)
    } finally {setBusy(false)}
  }
  return <Dialog title={title} className={className} close={()=>{if(!busy)close()}}>
    <form className="work-form panel-edit" onSubmit={event=>void action(event)}>
      <div className="panel-scroll"><fieldset disabled={busy}>{children}</fieldset></div>
      {error && <p className="error" role="alert">{error}</p>}
      <div className="panel-actions"><button type="button" className="chip" disabled={busy} onClick={close}>取消</button>
        <button className="primary" disabled={busy}>{busy?'正在保存…':submit}</button></div>
    </form>
  </Dialog>
}
