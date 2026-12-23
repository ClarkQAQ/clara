export const languages = { 'zh-CN': '简体中文', en: 'English' } as const
export type Locale = keyof typeof languages
export const fallbackLocale: Locale = 'zh-CN'
const key = 'clara.locale'

export function isLocale(value: unknown): value is Locale {
  return typeof value === 'string' && Object.hasOwn(languages, value)
}

export function matchLocale(preferences: readonly string[]): Locale {
  for (const preference of preferences) {
    const language = preference.split('-')[0].toLowerCase()
    if (language === 'en') return 'en'
    if (language === 'zh') return 'zh-CN'
  }
  return fallbackLocale
}

export function browserLocale(): Locale {
  try {
    const saved = localStorage.getItem(key)
    if (isLocale(saved)) return saved
  } catch {}
  return matchLocale(navigator.languages?.length ? navigator.languages : [navigator.language])
}

let current: Locale = fallbackLocale
const listeners = new Set<() => void>()

export function locale() {
  return current
}

export function subscribeLocale(listener: () => void) {
  listeners.add(listener)
  return () => { listeners.delete(listener) }
}

export function applyLocale(value: Locale) {
  document.documentElement.lang = value
  if (value === current) return
  current = value
  for (const listener of listeners) listener()
}

export function chooseBrowserLocale(value: Locale) {
  try { localStorage.setItem(key, value) } catch {}
  applyLocale(value)
}
