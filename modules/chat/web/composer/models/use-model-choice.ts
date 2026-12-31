import { usePageChange } from '../../../../../web/src/shared/api/page-events'
import React, { useEffect, useRef, useState } from 'react'
import { api } from '../../../../../web/src/shared/api/api'
import { useErrorReporter } from '../../../../../web/src/shared/errors/error-provider'
import type { Conversation } from '../../../../../web/src/rpc/cloud/v1/conversations_pb'
import type { ListModelsResponse } from '../../../../../web/src/rpc/cloud/v1/models_pb'
import { applyRuntimeModes, defaultChoice, resolveModelChoice, runtimeMode, runtimeModes, type ModelChoice } from './reasoning'
import { usePreferences } from '../../../../../web/src/shared/preferences/preferences-context'

type AgentKind='clara'|'chat'

function modelChoiceKey(account:string,kind:AgentKind) {
  return 'clara.model-choice.'+account+'.'+kind
}

function readModelChoice(account:string,kind:AgentKind):ModelChoice|undefined {
  try {
    const saved=JSON.parse(localStorage.getItem(modelChoiceKey(account,kind))??'null')
    if(typeof saved?.alias==='string' && typeof saved?.effort==='string')return {alias:saved.alias,effort:saved.effort,runtimeMode:kind==='chat'?runtimeMode(saved.runtimeMode):undefined}
  } catch {
    return undefined
  }
}

export function useModelChoice(accountId: string, chat: Conversation | undefined, showingAdmin: boolean,
  modelAccess: string | undefined, setTemporaryChat: React.Dispatch<React.SetStateAction<Conversation | undefined>>) {
  const report = useErrorReporter()
  const {composer} = usePreferences()
  const [catalog,setCatalog]=useState<ListModelsResponse>()
  const [modelChoices,setModelChoices]=useState(()=>({
    clara:readModelChoice(accountId,'clara'),
    chat:readModelChoice(accountId,'chat'),
  }))
  const saves = useRef(new Map<string, Promise<void>>())
  const acknowledged = useRef(new Map<string, ModelChoice>())
  const [overrides, setOverrides] = useState<Record<string,ModelChoice>>({})
  const [pendingModelSaves, setPendingModelSaves] = useState(() => new Map<string, Promise<void>>())

  const kind=chat?.clara?'clara':'chat'
  const modelSave = chat && pendingModelSaves.get(chat.id)
  const stored = chat && {alias:chat.modelAlias,effort:chat.reasoningEffort,runtimeMode:runtimeMode(chat.runtimeMode)}
  const override = chat && overrides[chat.id]
  const selection = resolveModelChoice(override ?? stored ?? modelChoices[kind] ?? defaultChoice, catalog)
  const modelChoice = applyRuntimeModes(selection, runtimeModes(composer, kind === 'clara'))
  const matches = override && stored && override.alias===stored.alias && override.effort===stored.effort && override.runtimeMode===stored.runtimeMode
  useEffect(() => {
    if (!chat || !matches || modelSave) return
    acknowledged.current.delete(chat.id)
    setOverrides(previous => {
      if (previous[chat.id]!==override) return previous
      const next = {...previous}
      delete next[chat.id]
      return next
    })
  }, [chat?.id, matches, modelSave, override])

  const catalogRequest=useRef<AbortController>(null)
  const refreshCatalog=()=>{
    catalogRequest.current?.abort()
    const controller=new AbortController()
    catalogRequest.current=controller
    const {signal}=controller
    void api.listModels({}, {signal}).then(value=>{
      if(!signal.aborted)setCatalog(value)
    }).catch(reason=>{if(!signal.aborted)report(reason)})
  }
  usePageChange('models', refreshCatalog, !showingAdmin)
  useEffect(()=>{
    if (showingAdmin) return
    refreshCatalog()
    return () => {
      catalogRequest.current?.abort()
    }
  },[showingAdmin, modelAccess])

  async function changeModel(next:ModelChoice) {
    const value = {...next, runtimeMode: kind==='clara' ? '' as const : runtimeMode(next.runtimeMode)}
    function remember() {
      setModelChoices(choices=>({...choices,[kind]:value}))
      try {localStorage.setItem(modelChoiceKey(accountId,kind),JSON.stringify(value))} catch { /* Keep the in-memory selection. */ }
    }
    if (!chat || !stored) { remember(); return }
    const id = chat.id
    setOverrides(items=>({...items,[id]:value}))
    const previous = saves.current.get(id) ?? Promise.resolve()
    const request = previous.catch(()=>{}).then(async () => {
      const result = await api.setConversationPresentation({id,modelAlias:value.alias,reasoningEffort:value.effort,runtimeMode:value.runtimeMode})
      acknowledged.current.set(id,value)
      if (result.conversation) setTemporaryChat(item => item?.id === id && result.conversation?.temporary
        ? {...result.conversation, title: item.title} : item)
      remember()
    })
    saves.current.set(id, request)
    setPendingModelSaves(new Map(saves.current))
    try {await request} catch (reason) {
      if (saves.current.get(id) === request) {
        const fallback = acknowledged.current.get(id) ?? stored
        setOverrides(items=>({...items,[id]:fallback}))
        refreshCatalog()
        report(reason)
      }
      throw reason
    } finally {
      if (saves.current.get(id) === request) {
        saves.current.delete(id)
        setPendingModelSaves(new Map(saves.current))
      }
    }
  }

  return {catalog, modelChoice, modelSave, pendingModelSaves, changeModel, refreshCatalog}
}
