import { useErrorMessage } from '../../errors/use-error-message'
import { t } from '../../i18n'
import { useState, type FormEvent, type ReactNode } from 'react'
import { Dialog } from '../dialog'
import { useErrorReporter } from '../../errors/error-provider'
import { isFormError } from '../../errors/errors'

export function EditDialog({title,close,save,children,submit=t('common.save'),className}: {
  title:string;close:()=>void;save:(data:FormData)=>Promise<unknown>;children:ReactNode;submit?:string;className?:string
}) {
  const [busy,setBusy]=useState(false)
  const [error,setError]=useErrorMessage()
  const report = useErrorReporter()
  async function action(event:FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy) return
    setBusy(true)
    setError(undefined)
    try {
      await save(new FormData(event.currentTarget))
      close()
    } catch (reason) {
      if (isFormError(reason)) setError(reason)
      else report(reason)
    } finally {setBusy(false)}
  }
  return <Dialog title={title} className={className} close={()=>{if(!busy)close()}}>
    <form className="work-form panel-edit" onSubmit={event=>void action(event)}>
      <div className="panel-scroll"><fieldset disabled={busy}>{children}</fieldset></div>
      {error && <p className="error" role="alert">{error}</p>}
      <div className="panel-actions"><button type="button" className="chip" disabled={busy} onClick={close}>{t('common.cancel')}</button>
        <button className="primary" disabled={busy}>{busy?t('common.saving'):submit}</button></div>
    </form>
  </Dialog>
}
