import { useEffect, useId, useState } from 'react'
import { Send, MessageCircle, MessagesSquare } from 'lucide-react'
import { QRCodeSVG } from 'qrcode.react'
import { api } from './api'
import { errorMessage, isFormError } from './errors'
import type { Channel } from './rpc/clara/v1/integrations_pb'

type Report = (error:unknown) => void

export const channelPlatforms = [
  {id:'telegram', label:'Telegram', icon:Send},
  {id:'wechat', label:'微信', icon:MessageCircle},
  {id:'wecom', label:'企业微信', icon:MessagesSquare},
]
const labels: Record<string,string> = Object.fromEntries(channelPlatforms.map(item => [item.id,item.label]))

export function channelLabel(platform:string) { return labels[platform] ?? platform }

export function Integrations({report,section,initialPlatform,onChannelsChange}: {report:Report;section:"voice"|"channels";initialPlatform?:string;onChannelsChange?:(channels:Channel[])=>void}) {
  const [channels, setChannels] = useState<Channel[]>([])
  const [platform, setPlatform] = useState(initialPlatform ?? 'telegram')
  const [voices, setVoices] = useState<string[]>([])
  const [voice, setVoice] = useState('')
  const [qr, setQR] = useState<{id:string;url:string}>()
  const [qrState, setQRState] = useState('')
  const [verification, setVerification] = useState('')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  function reportError(reason:unknown) {
    if (initialPlatform && isFormError(reason)) setError(errorMessage(reason))
    else report(reason)
  }
  const tabsID = useId()
  function selectPlatform(id:string) {
    setError('')
    setPlatform(id)
    setQR(undefined)
    setQRState('')
    setVerification('')
  }
  async function refreshChannels() {
    const items = (await api.listChannels({})).channels
    setChannels(items)
    onChannelsChange?.(items)
  }
  useEffect(() => {
    if(section==="channels"){void refreshChannels().catch(reportError);return}
    void api.getSpeech({}).then(value => {setVoices(value.voices);setVoice(value.selected)}).catch(reportError)
  }, [])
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
  if(section==="voice") return voices.length ? <div className="setting-group">
      <label className="setting-row">默认语音<select value={voice} onChange={event => {
        const selected = event.target.value
        void api.setSpeech({voice:selected}).then(() => setVoice(selected)).catch(reportError)
      }}>{voices.map(item => <option key={item}>{item}</option>)}</select></label>
    </div> : <p className="subtle">部署尚未配置语音服务。</p>
  return <>
    {initialPlatform && <div className="contact-platforms" role="tablist" aria-label="聊天渠道">
      {channelPlatforms.map(({id,label,icon:Icon}, index) => <button key={id} id={tabsID+id} type="button" role="tab" aria-selected={platform===id} aria-controls={tabsID+'panel'} tabIndex={platform===id?0:-1} disabled={saving} onClick={()=>selectPlatform(id)} onKeyDown={event=>{
        const next = event.key==='ArrowRight' ? (index+1)%channelPlatforms.length : event.key==='ArrowLeft' ? (index+channelPlatforms.length-1)%channelPlatforms.length : event.key==='Home' ? 0 : event.key==='End' ? channelPlatforms.length-1 : -1
        if (next<0) return
        event.preventDefault()
        selectPlatform(channelPlatforms[next].id)
        document.getElementById(tabsID+channelPlatforms[next].id)?.focus()
      }}>
        <span><Icon /></span>{label}
      </button>)}
    </div>}
    <div className={initialPlatform ? 'contact-binding' : 'setting-group'} id={initialPlatform?tabsID+'panel':undefined} role={initialPlatform?'tabpanel':undefined} aria-labelledby={initialPlatform?tabsID+platform:undefined}>
      {channels.filter(channel => !initialPlatform || channel.platform===platform).map(channel => <div key={channel.id} className="setting-row">
        <span>{channelLabel(channel.platform)}<small>{channel.peer}</small></span>
        <div className="inline">
          <button className="chip" onClick={() => void api.putChannel({channel:{...channel,enabled:!channel.enabled}}).then(refreshChannels).catch(reportError)}>{channel.enabled ? '暂停' : '启用'}</button>
          <button className="plain danger" onClick={() => void api.deleteChannel({id:channel.id}).then(refreshChannels).catch(reportError)}>解除</button>
        </div>
      </div>)}
      {(!initialPlatform || platform!=='wechat') && <form key={platform} className="device-form" onSubmit={async event => {
        event.preventDefault()
        if (saving) return
        const form = event.currentTarget
        const data = new FormData(form)
        setError('')
        setSaving(true)
        try {
          await api.putChannel({channel:{platform,peer:String(data.get('peer')),enabled:true},credential:String(data.get('credential'))})
          form.reset()
          await refreshChannels()
        } catch (reason) { reportError(reason) } finally { setSaving(false) }
      }}>
        <div className="field-grid">
          {!initialPlatform && <label>平台<select value={platform} onChange={event => setPlatform(event.target.value)}><option value="telegram">Telegram</option><option value="wecom">企业微信</option></select></label>}
          <label>{platform === 'telegram' ? 'Chat ID' : '会话 ID'}<input name="peer" required /></label>
          <label>{platform === 'telegram' ? 'Bot Token' : 'Bot ID:Secret'}<input name="credential" type="password" required autoComplete="off" /></label>
        </div>
        <div className="inline">
          <button className="chip" disabled={saving}>{saving?'正在连接…':'添加渠道'}</button>
          {!initialPlatform && <button className="chip" type="button" onClick={() => void api.startWeChat({}).then(value => {setQRState('');setQR(value)}).catch(reportError)}>连接微信</button>}
        </div>
      </form>}
      {initialPlatform && platform==='wechat' && !qr && <div className="contact-wechat">
        <MessageCircle /><p>连接微信，随时开始聊天</p><span className="subtle">扫描二维码后在微信中确认绑定。</span>
        <button className="primary" onClick={() => void api.startWeChat({}).then(value => {setQRState('');setQR(value)}).catch(reportError)}>连接微信</button>
      </div>}
      {qr && <div className="setting-row">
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
