import { describe, expect, test } from 'bun:test'
import { nsecEncode, npubEncode } from 'nostr-tools/nip19'
import { getPublicKey, verifyEvent, type Event } from 'nostr-tools/pure'
import { signNostrAuthorization } from './src/nostr-signing'

const secret = '01'.repeat(32)
const key = Uint8Array.from({length: 32}, () => 1)
const url = new URL('https://clara.example/api/nostr/login')
const body = '{"timezone":"Asia/Shanghai"}'

async function sign(value: string, signal = new AbortController().signal) {
  const header = await signNostrAuthorization(url, body, {method: 'private', value}, signal, () => {})
  expect(header).toStartWith('Nostr ')
  return JSON.parse(atob(header.slice(6))) as Event
}

describe('NIP-98 authorization', () => {
  test('proves the signing key and binds the exact HTTP request', async () => {
    const event = await sign(nsecEncode(key))
    expect(verifyEvent(event)).toBe(true)
    expect(event.pubkey).toBe(getPublicKey(key))
    expect(event.kind).toBe(27235)
    expect(event.content).toBe('')
    expect(event.tags).toContainEqual(['u', url.href])
    expect(event.tags).toContainEqual(['method', 'POST'])
    const payload = new Bun.CryptoHasher('sha256').update(body).digest('hex')
    expect(event.tags).toContainEqual(['payload', payload])
    expect(JSON.stringify(event)).not.toContain(secret)
  })

  test('repeated requests produce distinct event IDs', async () => {
    const [first, second] = await Promise.all([sign(secret), sign(secret)])
    expect(first.pubkey).toBe(second.pubkey)
    expect(first.id).not.toBe(second.id)
  })

  test('rejects an input that is not a valid secret key', async () => {
    await expect(sign(npubEncode(getPublicKey(key)))).rejects.toThrow('请输入有效的 nsec 或 64 位十六进制私钥')
    await expect(sign('00'.repeat(32))).rejects.toThrow('请输入有效的 nsec 或 64 位十六进制私钥')
  })

  test('cancels the signing attempt', async () => {
    await expect(sign(secret, AbortSignal.abort())).rejects.toHaveProperty('name', 'AbortError')
  })
})
