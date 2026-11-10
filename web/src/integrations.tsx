import { useEffect, useState } from 'react'
import { QRCodeSVG } from 'qrcode.react'
import { api } from './api'
import type { Channel } from './rpc/clara/v1/integrations_pb'

type Report = (error:unknown) => void

const labels: Record<string,string> = {telegram:'Telegram', wecom:'企业微信', wechat:'微信'}

export function channelLabel(platform:string) { return labels[platform] ?? platform }

export function Integrations({report,section}: {report:Report;section:"voice"|"channels"}) {
  const [channels, setChannels] = useState<Channel[]>([])
  const [platform, setPlatform] = useState('telegram')
  const [voices, setVoices] = useState<string[]>([])
  const [voice, setVoice] = useState('')
  const [qr, setQR] = useState<{id:string;url:string}>()
  const [qrState, setQRState] = useState('')
  const [verification, setVerification] = useState('')
  async function refreshChannels() { setChannels((await api.listChannels({})).channels) }
  useEffect(() => {
    if(section==="channels"){void refreshChannels().catch(report);return}
    void api.getSpeech({}).then(value => {setVoices(value.voices);setVoice(value.selected)}).catch(report)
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
        if (!controller.signal.aborted) {report(reason);setQR(undefined)}
      }
    }
    void poll()
    return () => controller.abort()
  }, [qr, qrState === 'need_verifycode'])
  if(section==="voice") return voices.length ? <div className="setting-group">
      <label className="setting-row">默认语音<select value={voice} onChange={event => {
        const selected = event.target.value
        void api.setSpeech({voice:selected}).then(() => setVoice(selected)).catch(report)
      }}>{voices.map(item => <option key={item}>{item}</option>)}</select></label>
    </div> : <p className="subtle">部署尚未配置语音服务。</p>
  return <>
    <div className="setting-group">
      {channels.map(channel => <div key={channel.id} className="setting-row">
        <span>{channelLabel(channel.platform)}<small>{channel.peer}</small></span>
        <div className="inline">
          <button className="chip" onClick={() => void api.putChannel({channel:{...channel,enabled:!channel.enabled}}).then(refreshChannels).catch(report)}>{channel.enabled ? '暂停' : '启用'}</button>
          <button className="plain danger" onClick={() => void api.deleteChannel({id:channel.id}).then(refreshChannels).catch(report)}>解除</button>
        </div>
      </div>)}
      <form className="device-form" onSubmit={event => {
        event.preventDefault()
        const form = event.currentTarget
        const data = new FormData(form)
        void api.putChannel({channel:{platform,peer:String(data.get('peer')),enabled:true},credential:String(data.get('credential'))})
          .then(() => {form.reset();return refreshChannels()}).catch(report)
      }}>
        <div className="field-grid">
          <label>平台<select value={platform} onChange={event => setPlatform(event.target.value)}><option value="telegram">Telegram</option><option value="wecom">企业微信</option></select></label>
          <label>{platform === 'telegram' ? 'Chat ID' : '会话 ID'}<input name="peer" required /></label>
          <label>{platform === 'telegram' ? 'Bot Token' : 'Bot ID:Secret'}<input name="credential" type="password" required autoComplete="off" /></label>
        </div>
        <div className="inline">
          <button className="chip">添加渠道</button>
          <button className="chip" type="button" onClick={() => void api.startWeChat({}).then(value => {setQRState('');setQR(value)}).catch(report)}>连接微信</button>
        </div>
      </form>
      {qr && <div className="setting-row">
        <QRCodeSVG value={qr.url} size={125} marginSize={2} />
        {qrState === 'need_verifycode' ? <form onSubmit={event => {
          event.preventDefault()
          void api.checkWeChat({id:qr.id,verification}).then(value => {
            setQRState(value.status)
            if (value.status === 'confirmed' || value.status === 'expired') {setQR(undefined);void refreshChannels().catch(report)}
          }).catch(report)
        }}><input aria-label="微信验证码" value={verification} onChange={event => setVerification(event.target.value)} /><button className="chip">提交</button></form> :
          <span>{qrState === 'scaned' ? '请在微信中确认' : '请使用微信扫码'}</span>}
        <button className="plain" onClick={() => setQR(undefined)}>关闭</button>
      </div>}
      {!qr && qrState === 'expired' && <p className="error">二维码已过期，请重新连接。</p>}
    </div>
  </>
}
