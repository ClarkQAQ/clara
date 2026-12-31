import { usePageChange, watchPage } from '../../../web/src/shared/api/page-events'
import { useErrorMessage } from '../../../web/src/shared/errors/use-error-message'
import { t } from '../../../web/src/shared/i18n'
import { MessageCircle, Send } from 'lucide-react'
import { QRCodeSVG } from 'qrcode.react'
import { useCallback, useEffect, useId, useState } from 'react'
import type { Channel, ChannelBot } from '../../../web/src/rpc/cloud/v1/integrations_pb'
import { api } from '../../../web/src/shared/api/api'
import type { ErrorHandler } from '../../../web/src/shared/errors/error-handler'
import { isFormError } from '../../../web/src/shared/errors/errors'
import { webTimeouts } from '../../../web/src/shared/api/timeouts'
import { LimitMeasurement } from '@clara/admin/web/system/admin-settings-inputs'
import { durationSetting } from '@clara/admin/web/system/admin-settings-values'
import { SettingsTabs } from '../../../web/src/shared/ui/forms/settings-components'
import { TelegramPairing } from './telegram-pairing'

export const channelPlatforms = [
  {id:'telegram', label:'Telegram', icon:Send},
  {id:'wechat', get label() { return t('settings.wechat') }, icon:MessageCircle},
]
const labels: Record<string,string> = Object.fromEntries(channelPlatforms.map(item => [item.id,item.label]))

function channelLabel(platform:string) { return labels[platform] ?? platform }

export function ChannelBindings({report,initialPlatform,onChannelsChange}: {
  report: ErrorHandler
  initialPlatform:string
  onChannelsChange:(channels:Channel[])=>void
}) {
  const [channels, setChannels] = useState<Channel[]>([])
  const [bots, setBots] = useState<ChannelBot[] | null>()
  const [saving, setSaving] = useState<string>()
  const [platform, setPlatform] = useState(initialPlatform)
  const [qr, setQR] = useState<{id:string;url:string}>()
  const [qrState, setQRState] = useState('')
  const [verification, setVerification] = useState('')
  const [error, setError] = useErrorMessage()
  const reportError = useCallback((reason:unknown) => {
    if (isFormError(reason)) setError(reason)
    else report(reason)
  }, [report])
  const tabsID = useId()
  function selectPlatform(id:string) {
    setError(undefined)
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
  usePageChange('channels', () => void refreshChannels().catch(reportError))
  useEffect(() => {
    if (!qr || qrState === 'need_verifycode') return
    const controller = new AbortController()
    async function watch(id: string) {
      try {
        for await (const {status} of watchPage('wechatId', id, controller.signal)) {
          setQRState(status)
          if (status === 'confirmed' || status === 'expired') {
            setQR(undefined)
            if (status === 'confirmed') await refreshChannels()
            return
          }
        }
      } catch (reason) {
        if (!controller.signal.aborted) {reportError(reason);setQR(undefined)}
      }
    }
    void watch(qr.id)
    return () => controller.abort()
  }, [qr, qrState === 'need_verifycode'])
  return <>
    <SettingsTabs className="contact-platforms" label={t('settings.channels')} id={tabsID}
      panelId={tabsID + '-panel'} value={platform} onChange={selectPlatform}
      items={channelPlatforms.map(({id, label, icon: Icon}) => ({id, label: <><span><Icon /></span>{label}</>}))} />
    <div className="contact-binding" id={tabsID + '-panel'} role="tabpanel" aria-labelledby={tabsID + '-' + platform + '-tab'}>
      {channels.filter(channel => channel.platform===platform).map(channel => <div key={channel.id}>
        <div className="setting-row">
          <span>{channelLabel(channel.platform)}<small>{channel.peer}</small></span>
          <div className="inline">
            <button className="chip" onClick={() => void api.putChannel({channel:{id:channel.id,enabled:!channel.enabled}}).then(refreshChannels).catch(reportError)}>{channel.enabled ? t('settings.pause') : t('common.enable')}</button>
            <button className="plain danger" onClick={() => void api.deleteChannel({id:channel.id}).then(refreshChannels).catch(reportError)}>{t('settings.disconnect')}</button>
          </div>
        </div>
        <form key={String(channel.transferTimeoutNs)} className="setting-row transfer-timeout" onSubmit={async event => {
          event.preventDefault()
          const form = new FormData(event.currentTarget)
          try {
            const transferTimeoutNs = form.get('idle') ? BigInt(durationSetting(form, 'idle', t('admin.limits.transferIdle')).slice(0, -2)) : 0n
            setSaving(channel.id)
            await api.putChannel({channel: {id: channel.id, enabled: channel.enabled, transferTimeoutNs}})
            await refreshChannels()
          } catch (error) {
            reportError(error)
          } finally {
            setSaving(undefined)
          }
        }}>
          <span>{t('admin.limits.transferIdle')}</span>
          <LimitMeasurement name="idle" label={t('admin.limits.transferIdle')} duration override={channel.transferTimeoutNs || undefined}
            inherited={BigInt(webTimeouts.http_timeout) * 1000000n} />
          <button type="submit" className="chip" disabled={!!saving}>{saving === channel.id ? t('common.saving') : t('common.save')}</button>
        </form>
      </div>)}
      {platform === 'telegram' && (bots === null ? <div className="setting-row">
        <span>{t('settings.configUnavailable')}</span>
        <button type="button" className="chip" onClick={loadChannels}>{t('common.retry')}</button>
      </div> : <TelegramPairing bot={bots?.find(bot => bot.platform === 'telegram')}
        loading={bots === undefined} onPaired={refreshChannels} />)}
      {platform==='wechat' && !qr && <div className="contact-wechat">
        <MessageCircle aria-hidden="true" />
        <button className="primary" onClick={() => void api.startWeChat({}).then(value => {setQRState('');setQR(value)}).catch(reportError)}>{t('settings.connectWechat')}</button>
      </div>}
      {qr && <div className="setting-row channel-qr">
        <QRCodeSVG value={qr.url} size={125} marginSize={2} />
        {qrState === 'need_verifycode' ? <form onSubmit={event => {
          event.preventDefault()
          void api.checkWeChat({id:qr.id,verification}).then(value => {
            setQRState(value.status)
            if (value.status === 'confirmed' || value.status === 'expired') {setQR(undefined);void refreshChannels().catch(reportError)}
          }).catch(reportError)
        }}><input aria-label={t('settings.wechatCode')} value={verification} onChange={event => setVerification(event.target.value)} /><button className="chip">{t('settings.submit')}</button></form> :
          <span>{qrState === 'scaned' ? t('settings.wechatConfirm') : t('settings.wechatScan')}</span>}
        <button className="plain" onClick={() => setQR(undefined)}>{t('common.close')}</button>
      </div>}
      {error && <p className="error" role="alert">{error}</p>}
      {!qr && qrState === 'expired' && <p className="error">{t('settings.qrExpired')}</p>}
    </div>
  </>
}
