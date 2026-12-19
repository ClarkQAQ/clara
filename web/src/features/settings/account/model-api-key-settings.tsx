import { useCallback, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import type { RotateAPIKeyResponse } from '../../../rpc/cloud/v1/accounts_pb'
import { api } from '../../../shared/api/api'
import { apiURL } from '../../../shared/api/requests'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { DisplayError } from '../../../shared/errors/errors'
import { ConfirmAction } from '../../../shared/ui/dialog'
import { SettingsGroup } from '../../../shared/ui/forms/settings-components'

function APIValueRow({label, value, fallback, children}: {label: string; value?: string; fallback?: string; children?: ReactNode}) {
  const report = useErrorReporter()
  const input = useRef<HTMLInputElement>(null)
  const [copied, setCopied] = useState('')

  async function copy(text: string) {
    try {
      await navigator.clipboard.writeText(text)
      if (input.current?.value === text) setCopied(text)
    } catch {
      if (input.current?.value !== text) return
      setCopied('')
      input.current.focus()
      input.current.select()
      report(new DisplayError('复制失败，请手动复制。'))
    }
  }

  return <div className="setting-row account-api-key-row">
    {value ? <input type="text" className="account-api-key" aria-label={label} ref={input} value={value}
      readOnly autoComplete="off" spellCheck={false} onFocus={event => event.currentTarget.select()} /> :
      <span className="subtle">{fallback}</span>}
    <div className="settings-row-controls">
      {value && <button type="button" className="chip" aria-label={'复制 ' + label} onClick={() => void copy(value)}>
        <span aria-live="polite">{copied === value ? '已复制' : '复制'}</span>
      </button>}
      {children}
    </div>
  </div>
}

export function ModelAPIKeySettings() {
  const report = useErrorReporter()
  const [key, setKey] = useState<Pick<RotateAPIKeyResponse, 'token' | 'lastFour'> | null>()
  const [confirmRotation, setConfirmRotation] = useState(false)
  const activeVisit = useRef<AbortSignal>(null)

  const loadKey = useCallback(async (signal: AbortSignal) => {
    setKey(undefined)
    try {
      const current = await api.getAPIKey({readOnly: true}, {signal})
      if (!signal.aborted) setKey(current)
    } catch (reason) {
      if (signal.aborted) return
      setKey(null)
      report(reason)
    }
  }, [report])

  useLayoutEffect(() => {
    const controller = new AbortController()
    activeVisit.current = controller.signal
    void loadKey(controller.signal)
    return () => controller.abort()
  }, [loadKey])

  async function rotateKey() {
    const signal = activeVisit.current
    if (!signal || signal.aborted) return
    try {
      const current = await api.rotateAPIKey({})
      if (signal.aborted) return
      setKey(current)
    } catch (reason) {
      if (!signal.aborted) throw reason
    }
  }

  return <>
    <SettingsGroup title="模型 API 密钥">
      <APIValueRow label="API 地址" value={apiURL('/v1').href} />
      {!key ? <div className="setting-row account-api-key-row">
        <span className="subtle" role="status">{key === undefined ? '正在读取密钥…' : '读取密钥失败'}</span>
        {key === null && <div className="settings-row-controls">
          <button type="button" className="chip" onClick={() => {
            if (activeVisit.current) void loadKey(activeVisit.current)
          }}>重试</button>
        </div>}
      </div> : <APIValueRow label="API 密钥" value={key.token} fallback={key.lastFour ? '••••' + key.lastFour : '暂无密钥'}>
        <button type="button" className="chip" onClick={event => {
          event.currentTarget.focus({preventScroll: true})
          setConfirmRotation(true)
        }}>轮换密钥</button>
      </APIValueRow>}
    </SettingsGroup>
    {confirmRotation && <ConfirmAction action={{
      title: '轮换 API 密钥',
      description: '生成新密钥后，旧密钥将立即失效。',
      label: '轮换密钥',
      danger: true,
      run: rotateKey,
    }} close={() => setConfirmRotation(false)} />}
  </>
}
