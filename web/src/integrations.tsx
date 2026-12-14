import { useCallback, useEffect, useId, useRef, useState } from 'react'
import { Send, MessageCircle } from 'lucide-react'
import { QRCodeSVG } from 'qrcode.react'
import { api } from './api'
import { errorMessage, isFormError } from './errors'
import { PanelStatus, usePanel } from './panels'
import { usePersonalAgentName } from './personal-agent-name'
import type { Channel, ChannelBot, CreateChannelPairingResponse } from './rpc/cloud/v1/integrations_pb'
import { SettingRow, SettingsGroup } from './settings-components'

type Report = (error:unknown) => void

export const channelPlatforms = [
  {id:'telegram', label:'Telegram', icon:Send},
  {id:'wechat', label:'微信', icon:MessageCircle},
]
const labels: Record<string,string> = Object.fromEntries(channelPlatforms.map(item => [item.id,item.label]))

export function channelLabel(platform:string) { return labels[platform] ?? platform }

function TelegramPairing({bot, loading, onPaired}: {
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

export function VoiceSettings({report}: {report:Report}) {
  const id = useId()
  const panel = usePanel(signal => api.getSpeech({}, {signal}))
  const [voice, setVoice] = useState<string>()
  const [saving, setSaving] = useState(false)
  const speech = panel.data
  const {refresh} = panel
  useEffect(() => {
    const reload = () => void refresh(true)
    window.addEventListener('billing-changed', reload)
    window.addEventListener('focus', reload)
    return () => {
      window.removeEventListener('billing-changed', reload)
      window.removeEventListener('focus', reload)
    }
  }, [refresh])

  async function changeVoice(selected: string) {
    setSaving(true)
    setVoice(selected)
    try {
      await api.setSpeech({voice: selected})
    } catch (reason) {
      report(reason)
    } finally {
      await refresh(true)
      setVoice(undefined)
      setSaving(false)
    }
  }

  return <SettingsGroup title="语音">
    <PanelStatus {...panel} />
    {speech && (speech.voices.length ? <SettingRow label="默认语音" controlId={id}>
      <select id={id} className="speech-voice-select" value={voice ?? speech.selected} disabled={saving}
        onChange={event => void changeVoice(event.target.value)}>
        {speech.voices.map(item => <option key={item}>{item}</option>)}
      </select>
    </SettingRow> : <SettingRow label="语音合成"><span className="subtle">未启用</span></SettingRow>)}
  </SettingsGroup>
}

export function ChannelBindings({report,initialPlatform,onChannelsChange}: {
  report:Report
  initialPlatform:string
  onChannelsChange:(channels:Channel[])=>void
}) {
  const [channels, setChannels] = useState<Channel[]>([])
  const [bots, setBots] = useState<ChannelBot[] | null>()
  const [platform, setPlatform] = useState(initialPlatform)
  const [qr, setQR] = useState<{id:string;url:string}>()
  const [qrState, setQRState] = useState('')
  const [verification, setVerification] = useState('')
  const [error, setError] = useState('')
  const reportError = useCallback((reason:unknown) => {
    if (isFormError(reason)) setError(errorMessage(reason))
    else report(reason)
  }, [report])
  const tabsID = useId()
  function selectPlatform(id:string) {
    setError('')
    setPlatform(id)
    setQR(undefined)
    setQRState('')
    setVerification('')
  }
  const refreshChannels = useCallback(async () => {
    const {channels:items,bots} = await api.listChannels({})
    setChannels(items)
    setBots(bots)
    onChannelsChange(items)
  }, [onChannelsChange])
  const loadChannels = useCallback(() => {
    setBots(undefined)
    void refreshChannels().catch(reason => {setBots(null);reportError(reason)})
  }, [refreshChannels, reportError])
  useEffect(() => {
    loadChannels()
  }, [loadChannels])
  useEffect(() => {
    if (!qr || qrState === 'need_verifycode') return
    const controller = new AbortController()
    async function poll() {
      try {
        const result = await api.checkWeChat({id:qr!.id}, {signal:controller.signal})
        setQRState(result.status)
        if (result.status === 'confirmed' || result.status === 'expired') {
          setQR(undefined)
          if (result.status === 'confirmed') await refreshChannels()
          return
        }
        if (result.status !== 'need_verifycode' && !controller.signal.aborted) setTimeout(() => {
          if (!controller.signal.aborted) void poll()
        }, 1200)
      } catch (reason) {
        if (!controller.signal.aborted) {reportError(reason);setQR(undefined)}
      }
    }
    void poll()
    return () => controller.abort()
  }, [qr, qrState === 'need_verifycode'])
  return <>
    <div className="contact-platforms" role="tablist" aria-label="聊天渠道">
      {channelPlatforms.map(({id,label,icon:Icon}, index) => <button key={id} id={tabsID+id} type="button" role="tab" aria-selected={platform===id} aria-controls={tabsID+'panel'} tabIndex={platform===id?0:-1} onClick={()=>selectPlatform(id)} onKeyDown={event=>{
        const next = event.key==='ArrowRight' ? (index+1)%channelPlatforms.length : event.key==='ArrowLeft' ? (index+channelPlatforms.length-1)%channelPlatforms.length : event.key==='Home' ? 0 : event.key==='End' ? channelPlatforms.length-1 : -1
        if (next<0) return
        event.preventDefault()
        selectPlatform(channelPlatforms[next].id)
        document.getElementById(tabsID+channelPlatforms[next].id)?.focus()
      }}>
        <span><Icon /></span>{label}
      </button>)}
    </div>
    <div className="contact-binding" id={tabsID+'panel'} role="tabpanel" aria-labelledby={tabsID+platform}>
      {channels.filter(channel => channel.platform===platform).map(channel => <div key={channel.id} className="setting-row">
        <span>{channelLabel(channel.platform)}<small>{channel.peer}</small></span>
        <div className="inline">
          <button className="chip" onClick={() => void api.putChannel({channel:{id:channel.id,enabled:!channel.enabled}}).then(refreshChannels).catch(reportError)}>{channel.enabled ? '暂停' : '启用'}</button>
          <button className="plain danger" onClick={() => void api.deleteChannel({id:channel.id}).then(refreshChannels).catch(reportError)}>解除</button>
        </div>
      </div>)}
      {platform === 'telegram' && (bots === null ? <div className="setting-row">
        <span>暂时无法读取渠道配置。</span>
        <button type="button" className="chip" onClick={loadChannels}>重试</button>
      </div> : <TelegramPairing bot={bots?.find(bot => bot.platform === 'telegram')}
        loading={bots === undefined} onPaired={refreshChannels} />)}
      {platform==='wechat' && !qr && <div className="contact-wechat">
        <MessageCircle aria-hidden="true" />
        <button className="primary" onClick={() => void api.startWeChat({}).then(value => {setQRState('');setQR(value)}).catch(reportError)}>连接微信</button>
      </div>}
      {qr && <div className="setting-row channel-qr">
        <QRCodeSVG value={qr.url} size={125} marginSize={2} />
        {qrState === 'need_verifycode' ? <form onSubmit={event => {
          event.preventDefault()
          void api.checkWeChat({id:qr.id,verification}).then(value => {
            setQRState(value.status)
            if (value.status === 'confirmed' || value.status === 'expired') {setQR(undefined);void refreshChannels().catch(reportError)}
          }).catch(reportError)
        }}><input aria-label="微信验证码" value={verification} onChange={event => setVerification(event.target.value)} /><button className="chip">提交</button></form> :
          <span>{qrState === 'scaned' ? '请在微信中确认' : '请使用微信扫码'}</span>}
        <button className="plain" onClick={() => setQR(undefined)}>关闭</button>
      </div>}
      {error && <p className="error" role="alert">{error}</p>}
      {!qr && qrState === 'expired' && <p className="error">二维码已过期，请重新连接。</p>}
    </div>
  </>
}
