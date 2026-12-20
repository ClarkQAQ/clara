import { Code, ConnectError } from '@connectrpc/connect'
import { useEffect, useRef, useState } from 'react'
import { useLimits } from '../../../shared/api/limits'
import { api } from '../../../shared/api/api'
import { apiURL } from '../../../shared/api/requests'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { DisplayError } from '../../../shared/errors/errors'
import type { ConfirmActionOptions } from '../../../shared/ui/dialog'
import { SettingsDisclosureChevron } from '../../../shared/ui/forms/settings-components'
import { CheckIcon, CopyIcon, EyeIcon, EyeOffIcon } from '../../../shared/ui/openai-icons'
import { TooltipButton } from '../../../shared/ui/tooltip'

function CopyField({ label, value, copyLabel }: { label: string; value: string; copyLabel: string }) {
  const input = useRef<HTMLInputElement>(null)
  const [copiedValue, setCopiedValue] = useState('')

  async function copy() {
    try {
      await navigator.clipboard.writeText(value)
      setCopiedValue(value)
    } catch {
      input.current?.focus()
      input.current?.select()
    }
  }

  const copied = copiedValue === value
  return <div className="automation-copy-field">
    <input aria-label={label} ref={input} readOnly value={value} onFocus={event => event.currentTarget.select()} />
    <button type="button" className="chip" onClick={() => void copy()}>
      {copied ? <CheckIcon /> : <CopyIcon />}{copied ? '已复制' : copyLabel}
    </button>
  </div>
}

export function InboxEndpoint({ automationId, confirm }: { automationId: string; confirm: (action: ConfirmActionOptions) => void }) {
  const [open, setOpen] = useState(false)
  const {inbox_bytes} = useLimits()
  const address = apiURL('/automations/' + encodeURIComponent(automationId) + '/inbox').href
  const example = [
    "curl '" + address + "' \\",
    "  -H 'Authorization: Bearer YOUR_INBOX_TOKEN' \\",
    "  -H 'Content-Type: application/json' \\",
    "  -H 'Idempotency-Key: build-42' \\",
    '  --data \'' + JSON.stringify({ topic: 'ci.build', subject: '构建完成', body: '构建 #42 已通过' }) + '\'',
  ].join('\n')
  return <><div className="automation-meta-row automation-endpoint">
    <span>收件地址</span>
    <div className="automation-address-actions">
      <CopyField label="收件地址" value={address} copyLabel="复制地址" />
      <button type="button" className="automation-disclosure-button" aria-expanded={open} aria-controls="automation-api-help" onClick={() => setOpen(!open)}>
        API 用法<SettingsDisclosureChevron />
      </button>
    </div>
    <div id="automation-api-help" className="automation-api" hidden={!open}>
      <p>向收件地址发送 POST 请求。请求体支持最多 {inbox_bytes} 字节的有效 JSON。填写 <code>subject</code>（标题）、<code>topic</code>（主题）和 <code>body</code>（正文）可在收件箱中显示对应信息。</p>
      <pre><code>{example}</code></pre>
      <p>HTTP 202 返回消息 <code>id</code>。重试同一条消息时，复用可选的 <code>Idempotency-Key</code> 可避免重复触发。规则暂停时返回 HTTP 409。</p>
    </div>
  </div><InboxCredential automationId={automationId} confirm={confirm} /></>
}

function InboxCredential({ automationId, confirm }: { automationId: string; confirm: (action: ConfirmActionOptions) => void }) {
  const report = useErrorReporter()
  const [credential, setCredential] = useState<{ token: string; error?: string }>()
  const [visible, setVisible] = useState(false)
  const [copied, setCopied] = useState(false)
  const reading = useRef<AbortController>(undefined)
  const copyRevision = useRef(0)

  useEffect(() => {
    const request = new AbortController()
    reading.current = request
    void api.getAutomationInboxToken({ automationId }, { signal: request.signal }).then(result => {
      if (!request.signal.aborted) setCredential(result)
    }).catch(reason => {
      if (request.signal.aborted) return
      const error = ConnectError.from(reason).code === Code.FailedPrecondition
        ? '令牌无法读取，重置后可查看'
        : '读取失败，请刷新后重试'
      setCredential({ token: '', error })
    })
    return () => request.abort()
  }, [automationId])

  function reset() {
    confirm({
      title: '重置收件令牌',
      description: '重置后旧令牌会立即失效，请更新向该地址发消息的系统。',
      label: '重置令牌',
      run: async () => {
        const result = await api.rotateAutomationInboxToken({ automationId })
        reading.current?.abort()
        copyRevision.current++
        setCredential(result)
        setVisible(false)
        setCopied(false)
      },
    })
  }

  async function copy(token: string) {
    const revision = ++copyRevision.current
    try {
      await navigator.clipboard.writeText(token)
      if (revision === copyRevision.current) setCopied(true)
    } catch {
      if (revision === copyRevision.current) report(new DisplayError('复制失败，请显示令牌后手动复制。'))
    }
  }

  const token = credential?.token
  const placeholder = credential ? credential.error ?? '原令牌继续有效，重置后可查看' : '正在读取令牌…'
  return <div className="automation-meta-row automation-token-row">
    <span>收件令牌</span>
    <div className="automation-token-actions">
      <div className="automation-token-field">
        <input aria-label="收件令牌" type={visible ? 'text' : 'password'} readOnly autoComplete="off" spellCheck={false}
          value={token ?? ''} placeholder={token ? undefined : placeholder} />
        <TooltipButton className="icon" label={visible ? '隐藏令牌' : '显示令牌'} disabled={!token}
          onClick={() => setVisible(!visible)}>
          {visible ? <EyeOffIcon /> : <EyeIcon />}
        </TooltipButton>
      </div>
      <button type="button" className="chip" aria-label="复制令牌" disabled={!token} onClick={() => { if (token) void copy(token) }}>
        {copied ? <CheckIcon /> : <CopyIcon />}{copied ? '已复制' : '复制令牌'}
      </button>
      <button type="button" className="chip" onClick={event => {
        event.currentTarget.focus({ preventScroll: true })
        reset()
      }}>重置令牌</button>
    </div>
  </div>
}
