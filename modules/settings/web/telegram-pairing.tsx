import { usePageRevision } from '../../../web/src/shared/api/page-events'
import { rich, t } from '../../../web/src/shared/i18n'
import { useEffect, useRef, useState } from 'react'
import type { ChannelBot, CreateChannelPairingResponse } from '../../../web/src/rpc/cloud/v1/integrations_pb'
import { api } from '../../../web/src/shared/api/api'
import { DisplayError, errorMessage } from '../../../web/src/shared/errors/errors'
import { usePersonalAgentName } from '@clara/personal-agent/web/personal-agent-name'

export function TelegramPairing({bot, loading, onPaired}: {
  bot?:ChannelBot
  loading:boolean
  onPaired:()=>Promise<void>
}) {
  const personalAgentName = usePersonalAgentName()
  const [pairing, setPairing] = useState<CreateChannelPairingResponse>()
  const [checked, setChecked] = useState<{id:string;status:string}>()
  const [now, setNow] = useState(Date.now)
  const [copied, setCopied] = useState('')
  const [creating, setCreating] = useState(false)
  const [error, setError] = useState<unknown>()
  const revision = usePageRevision('pairing', !!pairing)
  const [checkError, setCheckError] = useState<unknown>()
  const issue = error || checkError
  const creation = useRef<AbortController | undefined>(undefined)

  useEffect(() => () => creation.current?.abort(), [])
  useEffect(() => {
    if (!pairing) return
    const controller = new AbortController()
    const {signal} = controller
    const id = pairing.id
    const clock = window.setInterval(() => setNow(Date.now()), 1000)
    async function check() {
      try {
        const result = await api.checkChannelPairing({id}, {signal})
        if (signal.aborted) return
        if (result.status === 'confirmed') await onPaired()
        if (signal.aborted) return
        setCheckError(undefined)
        setChecked({id, status:result.status})
        if (result.status === 'confirmed' || result.status === 'expired') {
          window.clearInterval(clock)
          window.clearTimeout(timer)
          return
        }
      } catch (reason) {
        if (!signal.aborted) setCheckError(reason)
      }
    }
    const delay = Number(pairing.expiresAt) - Date.now()
    const timer = delay > 0 ? window.setTimeout(() => void check(), delay + 100) : undefined
    void check()
    return () => {
      controller.abort()
      window.clearInterval(clock)
      window.clearTimeout(timer)
    }
  }, [pairing, onPaired, revision])

  async function create() {
    if (creation.current) return
    const request = new AbortController()
    creation.current = request
    setError(undefined)
    setCreating(true)
    try {
      const result = await api.createChannelPairing({platform:'telegram'}, {signal:request.signal})
      if (request.signal.aborted) return
      setNow(Date.now())
      setCheckError(undefined)
      setPairing(result)
    } catch (reason) {
      if (!request.signal.aborted) setError(reason)
    } finally {
      creation.current = undefined
      if (!request.signal.aborted) setCreating(false)
    }
  }

  async function copy(code:string) {
    setError(undefined)
    try {
      await navigator.clipboard.writeText(code)
      setCopied(code)
    } catch {
      setError(new DisplayError(() => t('settings.telegram.copyFailed')))
    }
  }

  if (loading) return <p className="subtle">{t('settings.telegram.loading')}</p>
  if (!bot) return <p className="subtle">{t('settings.telegram.unavailable')}</p>
  const status = checked?.id === pairing?.id ? checked?.status : 'pending'
  const pending = pairing && status === 'pending'
  const seconds = pairing ? Math.max(0, Math.ceil((Number(pairing.expiresAt) - now) / 1000)) : 0
  const remaining = seconds >= 60 ? t('settings.telegram.minutes', { count: Math.ceil(seconds / 60) }) : seconds > 0 ? t('settings.telegram.seconds', { count: seconds }) : t('settings.telegram.expires')
  const username = bot.username ? '@' + bot.username : ''
  return <div className="channel-pairing">
    <div className="setting-row">
      <span>{rich('settings.telegram.code', { hint: <small>{t('settings.telegram.hint', { username: username && ' ' + username })}</small> })}</span>
      <button type="button" className="chip channel-pairing-generate" disabled={creating} onClick={() => void create()}>
        {creating ? t('settings.telegram.generating') : pending || status === 'expired' ? t('settings.telegram.regenerate') : t('settings.telegram.generate')}
      </button>
    </div>
    {pending && <>
      <div className="setting-row">
        <span><code className="channel-pairing-code">{pairing.code}</code><small>{remaining}</small></span>
        <button type="button" className="chip" disabled={creating} onClick={() => void copy(pairing.code)}>
          {copied === pairing.code ? t('common.copied') : t('settings.telegram.copy')}
        </button>
      </div>
      <p className="subtle">{rich('settings.telegram.group', { command: <code>/pair{username || t('settings.telegram.username')} {pairing.code}</code>, name: personalAgentName })}</p>
    </>}
    <p className={status === 'expired' ? 'subtle' : undefined} role="status">
      {status === 'confirmed' ? t('settings.telegram.connected') : status === 'expired' ? t('settings.telegram.expired') : ''}
    </p>
    {!!issue && <p className="error" role="alert">{errorMessage(issue)}</p>}
  </div>
}
