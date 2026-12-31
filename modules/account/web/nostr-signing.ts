import { webTimeouts } from '../../../web/src/shared/api/timeouts'
import { t } from '../../../web/src/shared/i18n'
import type { BunkerPointer, BunkerSigner } from 'nostr-tools/nip46'
import { decode } from 'nostr-tools/nip19'
import { finalizeEvent, generateSecretKey, getPublicKey, type Event, type EventTemplate } from 'nostr-tools/pure'
import { DisplayError } from '../../../web/src/shared/errors/errors'

export type NostrCredentials = { method: 'extension' } | { method: 'remote' | 'private'; value: string }

type SignEvent = (event: EventTemplate) => Promise<Event> | Event

declare global {
  interface Window {
    nostr?: { signEvent: SignEvent }
  }
}

const hexKey = /^[a-f0-9]{64}$/i

function toHex(bytes: Uint8Array) {
  return Array.from(bytes, value => value.toString(16).padStart(2, '0')).join('')
}

function privateKey(value: string) {
  let key: Uint8Array | undefined
  try {
    const input = value.trim()
    if (hexKey.test(input)) {
      key = Uint8Array.from(input.match(/../g)!, pair => Number.parseInt(pair, 16))
    } else {
      const parsed = decode(input)
      if (parsed.type === 'nsec') key = parsed.data
    }
    if (key) {
      getPublicKey(key)
      return key
    }
  } catch {
    key?.fill(0)
  }
  throw new DisplayError(() => t('auth.nostr.invalidKey'))
}

function bunkerPointer(value: string): BunkerPointer {
  try {
    const url = new URL(value.trim())
    if (url.protocol === 'bunker:' && hexKey.test(url.hostname) && !url.username && !url.password && !url.port &&
      !url.hash && (url.pathname === '' || url.pathname === '/')) {
      const relays = new Set<string>()
      for (const value of url.searchParams.getAll('relay')) {
        const relay = new URL(value)
        if (relay.protocol !== 'wss:' || relay.username || relay.password || relay.hash) throw new Error()
        relays.add(relay.href)
      }
      if (relays.size) return {pubkey: url.hostname.toLowerCase(), relays: [...relays], secret: url.searchParams.get('secret')}
    }
  } catch {
    // Use the same error for an invalid connection URI or relay address.
  }
  throw new DisplayError(() => t('auth.nostr.invalidUrl'))
}

async function signWithExtension(event: EventTemplate, signal: AbortSignal) {
  const signer = window.nostr
  if (typeof signer?.signEvent !== 'function') throw new DisplayError(() => t('auth.nostr.enable'))
  signal.throwIfAborted()
  try {
    return await signer.signEvent(event)
  } catch {
    signal.throwIfAborted()
    throw new DisplayError(() => t('auth.nostr.incomplete'))
  }
}

async function signRemotely(pointer: BunkerPointer, event: () => EventTemplate, signal: AbortSignal, authorize: (url: string) => void) {
  const [{BunkerSigner: RemoteSigner}, {SimplePool}] = await Promise.all([import('nostr-tools/nip46'), import('nostr-tools/pool')])
  signal.throwIfAborted()
  const clientKey = generateSecretKey()
  const {web_signer_timeout: timeout, web_signer_auth_timeout: authTimeout} = webTimeouts
  class SigningPool extends SimplePool {
    override async ensureRelay(...args: Parameters<typeof SimplePool.prototype.ensureRelay>) {
      const relay = await super.ensureRelay(...args)
      relay.publishTimeout = Math.max(timeout, authTimeout)
      return relay
    }
  }
  const pool = new SigningPool()
  pool.maxWaitForConnection = timeout
  let signer: BunkerSigner | undefined
  let connected = false
  let releaseTimer: ReturnType<typeof setTimeout> | undefined
  const close = () => {
    clearTimeout(releaseTimer)
    signal.removeEventListener('abort', close)
    void signer?.close()
    pool.destroy()
    clientKey.fill(0)
  }
  signal.addEventListener('abort', close, {once: true})
  try {
    signer = RemoteSigner.fromBunker(clientKey, pointer, {pool, timeout, authTimeout, onauth(value) {
      if (!signal.aborted && releaseTimer === undefined) {
        try {
          const url = new URL(value)
          if (url.protocol === 'https:' && !url.username && !url.password) {
            authorize(url.href)
            return
          }
        } catch {
          // Reject invalid authorization URLs as a signing failure.
        }
        close()
      }
    }})
    const metadata = JSON.stringify({name: 'Clara', url: location.origin})
    await signer.sendRequest('connect', [pointer.pubkey, pointer.secret ?? '', 'sign_event:27235', metadata])
    connected = true
    const pubkey = await signer.getPublicKey()
    authorize('')
    const signed = await signer.signEvent(event())
    if (signed.pubkey !== pubkey) throw new DisplayError(() => t('auth.nostr.mismatch'))
    return signed
  } catch (error) {
    signal.throwIfAborted()
    if (error instanceof DisplayError) throw error
    throw new DisplayError(() => t('auth.nostr.remoteFailed'))
  } finally {
    if (connected && signer && !signal.aborted) {
      releaseTimer = setTimeout(close, timeout)
      void signer.logout().then(close, close)
    } else {
      close()
    }
  }
}

export async function signNostrAuthorization(url: URL, body: string, credentials: NostrCredentials, signal: AbortSignal,
  authorize: (url: string) => void) {
  if (!crypto.subtle) throw new DisplayError(() => t('auth.nostr.https'))
  const digest = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(body))
  signal.throwIfAborted()
  const event = (): EventTemplate => ({
    kind: 27235,
    created_at: Math.floor(Date.now() / 1000),
    content: '',
    tags: [['u', url.href], ['method', 'POST'], ['payload', toHex(new Uint8Array(digest))], ['nonce', crypto.randomUUID()]],
  })

  let signed: Event
  if (credentials.method === 'extension') {
    signed = await signWithExtension(event(), signal)
  } else if (credentials.method === 'remote') {
    signed = await signRemotely(bunkerPointer(credentials.value), event, signal, authorize)
  } else {
    const key = privateKey(credentials.value)
    try {
      signed = finalizeEvent(event(), key)
    } finally {
      key.fill(0)
    }
  }

  signal.throwIfAborted()
  const bytes = new TextEncoder().encode(JSON.stringify(signed))
  return 'Nostr ' + btoa(Array.from(bytes, byte => String.fromCharCode(byte)).join(''))
}
