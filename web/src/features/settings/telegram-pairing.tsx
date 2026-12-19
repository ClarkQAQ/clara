import { useEffect, useRef, useState } from 'react'
import type { ChannelBot, CreateChannelPairingResponse } from '../../rpc/cloud/v1/integrations_pb'
import { api } from '../../shared/api/api'
import { errorMessage } from '../../shared/errors/errors'
import { usePersonalAgentName } from '../personal-agent/personal-agent-name'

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
  const [error, setError] = useState('')
  const [pollError, setPollError] = useState('')
  const creation = useRef<AbortController | undefined>(undefined)

  useEffect(() => () => creation.current?.abort(), [])
  useEffect(() => {
    if (!pairing) return
    const controller = new AbortController()
    const {signal} = controller
    const id = pairing.id
    let timer: number
    const clock = window.setInterval(() => setNow(Date.now()), 1000)
    async function check() {
      try {
        const result = await api.checkChannelPairing({id}, {signal})
        if (signal.aborted) return
        if (result.status === 'confirmed') await onPaired()
        if (signal.aborted) return
        setPollError('')
        setChecked({id, status:result.status})
        if (result.status === 'confirmed' || result.status === 'expired') {
          window.clearInterval(clock)
          return
        }
      } catch (reason) {
        if (!signal.aborted) setPollError(errorMessage(reason))
      }
      if (!signal.aborted) timer = window.setTimeout(() => void check(), 1200)
    }
    void check()
    return () => {
      controller.abort()
      window.clearInterval(clock)
      window.clearTimeout(timer)
    }
  }, [pairing, onPaired])

  async function create() {
    if (creation.current) return
    const request = new AbortController()
    creation.current = request
    setError('')
    setCreating(true)
    try {
      const result = await api.createChannelPairing({platform:'telegram'}, {signal:request.signal})
      if (request.signal.aborted) return
      setNow(Date.now())
      setPollError('')
      setPairing(result)
    } catch (reason) {
      if (!request.signal.aborted) setError(errorMessage(reason))
    } finally {
      creation.current = undefined
      if (!request.signal.aborted) setCreating(false)
    }
  }

  async function copy(code:string) {
    setError('')
    try {
      await navigator.clipboard.writeText(code)
      setCopied(code)
    } catch {
      setError('复制失败，请选中配对码后手动复制。')
    }
  }

  if (loading) return <p className="subtle">正在读取渠道配置…</p>
  if (!bot) return <p className="subtle">此部署尚未配置 Telegram 机器人。</p>
  const status = checked?.id === pairing?.id ? checked?.status : 'pending'
  const pending = pairing && status === 'pending'
  const seconds = pairing ? Math.max(0, Math.ceil((Number(pairing.expiresAt) - now) / 1000)) : 0
  const remaining = seconds >= 60 ? `${Math.ceil(seconds / 60)} 分钟后过期` : seconds > 0 ? `${seconds} 秒后过期` : '即将过期'
  const username = bot.username ? '@' + bot.username : ''
  return <div className="channel-pairing">
    <div className="setting-row">
      <span>配对码<small>在要绑定的 Telegram 会话中，把配对码发送给机器人{username && ' ' + username}。</small></span>
      <button type="button" className="chip channel-pairing-generate" disabled={creating} onClick={() => void create()}>
        {creating ? '正在生成…' : pending || status === 'expired' ? '重新生成配对码' : '生成配对码'}
      </button>
    </div>
    {pending && <>
      <div className="setting-row">
        <span><code className="channel-pairing-code">{pairing.code}</code><small>{remaining}</small></span>
        <button type="button" className="chip" disabled={creating} onClick={() => void copy(pairing.code)}>
          {copied === pairing.code ? '已复制' : '复制配对码'}
        </button>
      </div>
      <p className="subtle">
        在群里发送 <code>/pair{username || '@机器人用户名'} {pairing.code}</code>。
        群成员可以触发 {personalAgentName}，回复在群内可见。
      </p>
    </>}
    <p className={status === 'expired' ? 'subtle' : undefined} role="status">
      {status === 'confirmed' ? '配对成功。' : status === 'expired' ? '配对码已过期，请重新生成。' : ''}
    </p>
    {(error || pollError) && <p className="error" role="alert">{error || pollError}</p>}
  </div>
}
