import { t } from '../../i18n'
import { useCallback, useEffect, useRef, useState } from 'react'
import { useErrorReporter } from '../../errors/error-provider'
import './settings-list.css'

export function usePanel<T>(load:(signal:AbortSignal)=>Promise<T>, key='') {
  const report = useErrorReporter()
  const [data,setData]=useState<T>()
  const [failed,setFailed]=useState(false)
  const [busy,setBusy]=useState(true)
  const active=useRef<AbortController>(null)
  const read=useRef(load)
  read.current=load
  const refresh=useCallback(async (quiet=false)=>{
    active.current?.abort()
    const request=new AbortController()
    active.current=request
    if (!quiet) setBusy(true)
    setFailed(false)
    try {
      const result=await read.current(request.signal)
      if (!request.signal.aborted) setData(result)
    } catch (reason) {
      if (!request.signal.aborted) {
        setFailed(true)
        if (!quiet) report(reason)
      }
    } finally {
      if (!request.signal.aborted) setBusy(false)
    }
  },[report])
  useEffect(()=>{
    void refresh()
    return ()=>active.current?.abort()
  },[refresh,key])
  return {data,error:failed ? t('common.loadFailed') : '',busy,refresh}
}

export function PanelStatus({busy,error,refresh}: {busy:boolean;error:string;refresh:()=>void}) {
  return <>
    {busy && <p className="subtle" role="status">{t('common.loading')}</p>}
    {error && <div role="status" className="panel-error"><span>{error}</span><button className="chip" onClick={refresh}>{t('common.retry')}</button></div>}
  </>
}
