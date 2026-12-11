const browserIdKey = 'clara-browser-id'
export const tokenKey = 'clara-session'
export const pendingOIDCTokenKey = 'clara-oidc-session'

export function isMfaChallenge(value: string | null): value is string {
  return !!value && /^mfa_[0-9a-f]{64}$/.test(value)
}

function withBrowserLock<T>(name: string, run: () => Promise<T>, signal?: AbortSignal): Promise<T> {
  return navigator.locks ? navigator.locks.request(name, {signal}, () => run()) : run()
}

function newBrowserId() {
  const bytes = crypto.getRandomValues(new Uint8Array(16))
  bytes[6] = (bytes[6] & 0x0f) | 0x40
  bytes[8] = (bytes[8] & 0x3f) | 0x80
  const hex = Array.from(bytes, byte => byte.toString(16).padStart(2, '0')).join('')
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`
}

export function browserId() {
  return withBrowserLock(browserIdKey, async () => {
    const current = localStorage.getItem(browserIdKey)
    if (current && /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/.test(current)) return current
    const id = newBrowserId()
    localStorage.setItem(browserIdKey, id)
    return id
  })
}

export function sessionTokenStorage() {
  return sessionStorage.getItem(tokenKey) === null ? localStorage : sessionStorage
}

export function sessionToken() {
  return sessionTokenStorage().getItem(tokenKey)
}

export function storeBrowserSession<T>(token: string, validate: (token: string) => Promise<T>, signal?: AbortSignal) {
  return withBrowserLock(tokenKey, async () => {
    while (true) {
      signal?.throwIfAborted()
      const current = localStorage.getItem(tokenKey)
      const value = await validate(token)
      signal?.throwIfAborted()
      // Recheck after a concurrent write in browsers without Web Locks.
      if (localStorage.getItem(tokenKey) !== current) continue
      localStorage.setItem(tokenKey, token)
      sessionStorage.removeItem(tokenKey)
      return value
    }
  }, signal)
}

export function clearSessionToken(storage: Storage, token: string | null) {
  async function clear() {
    const current = storage.getItem(tokenKey)
    if (current !== null && current !== token) return false
    storage.removeItem(tokenKey)
    return true
  }
  return storage === localStorage ? withBrowserLock(tokenKey, clear) : clear()
}
