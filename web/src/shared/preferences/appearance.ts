import { t } from '../i18n'
import { create, fromJson } from '@bufbuild/protobuf'
import { DisplayError } from '../errors/errors'
import { AppearanceProfileSchema, AppearanceSettingsSchema, type AppearanceProfile, type AppearanceSettings } from '../../rpc/cloud/v1/preferences_pb'

export const accents: Record<string, string> = {
  gray: '#73798b',
  blue: '#1876ab',
  yellow: '#a36e13',
  pink: '#9d527a',
  lime: '#577518',
  purple: '#7760ad',
}

export const defaultProfile = () =>
  create(AppearanceProfileSchema, {
    preset: 'clara',
    accent: 'pink',
    interfaceSize: 14,
    contentSize: 15,
    codeSize: 12,
    contrast: 60,
  })

export const defaultAppearance = () =>
  create(AppearanceSettingsSchema, {
    mode: 'dark',
    shared: defaultProfile(),
    light: defaultProfile(),
    dark: defaultProfile(),
    reducedMotion: 'system',
    diffStyle: 'color',
  })

export const hexColor = /^#[a-f\d]{6}$/i
export function validAppearance(a: AppearanceSettings) {
  return (
    ['system', 'light', 'dark'].includes(a.mode) &&
    ['system', 'on', 'off'].includes(a.reducedMotion) &&
    ['color', 'sign'].includes(a.diffStyle) &&
    [a.shared, a.light, a.dark].every(
      (p) =>
        p &&
        ['clara', 'neutral', 'paper'].includes(p.preset) &&
        (Object.hasOwn(accents, p.accent) || hexColor.test(p.accent)) &&
        [p.lightBackground, p.lightForeground, p.darkBackground, p.darkForeground].every(
          (c) => !c || hexColor.test(c),
        ) &&
        Number.isInteger(p.interfaceSize) &&
        p.interfaceSize >= 12 &&
        p.interfaceSize <= 20 &&
        Number.isInteger(p.contentSize) &&
        p.contentSize >= 12 &&
        p.contentSize <= 24 &&
        Number.isInteger(p.codeSize) &&
        p.codeSize >= 10 &&
        p.codeSize <= 20 &&
        Number.isInteger(p.contrast) &&
        p.contrast >= 0 &&
        p.contrast <= 100,
    )
  )
}

export function parseAppearance(value: unknown) {
  const a = fromJson(
    AppearanceSettingsSchema,
    value as Parameters<typeof fromJson<typeof AppearanceSettingsSchema>>[1],
  )
  if (!validAppearance(a)) throw new DisplayError(() => t('shared.invalidTheme'))
  return a
}

export function resolvedMode(
  a: AppearanceSettings,
  systemLight = matchMedia('(prefers-color-scheme: light)').matches,
): 'light' | 'dark' {
  return a.mode === 'light' || (a.mode === 'system' && systemLight) ? 'light' : 'dark'
}

export function activeProfile(a: AppearanceSettings, mode = resolvedMode(a)) {
  return (a.separateModes ? a[mode] : a.shared) ?? defaultProfile()
}

export function profileColors(p: AppearanceProfile, mode: 'light' | 'dark') {
  const light = mode === 'light'
  const background = light ? p.lightBackground : p.darkBackground
  const foreground = light ? p.lightForeground : p.darkForeground
  return {
    background:
      background ||
      (p.preset === 'paper'
        ? light
          ? '#f7f3e8'
          : '#171510'
        : p.preset === 'neutral'
          ? light
            ? '#fafafa'
            : '#171717'
          : light
            ? '#ffffff'
            : '#0e0e0e'),
    foreground:
      foreground || (p.preset === 'paper' ? (light ? '#302d26' : '#e7e0d1') : light ? '#202020' : '#ededed'),
  }
}

export function applyAppearance(a: AppearanceSettings) {
  const mode = resolvedMode(a)
  const p = activeProfile(a, mode)
  const colors = profileColors(p, mode)
  const root = document.documentElement
  root.dataset.theme = a.mode
  root.dataset.resolvedTheme = mode
  root.dataset.accent = p.accent
  root.dataset.diffStyle = a.diffStyle
  root.dataset.fullWidth = String(a.fullWidth)
  const reduced =
    a.reducedMotion === 'on' ||
    (a.reducedMotion === 'system' && matchMedia('(prefers-reduced-motion: reduce)').matches)
  root.dataset.reducedMotion = String(reduced)
  const mix = (amount: number) => `color-mix(in srgb, ${colors.foreground} ${amount}%, ${colors.background})`
  const chrome = mode === 'light'
    ? mix(4)
    : p.preset === 'clara' && !p.darkBackground
      ? '#000'
      : `color-mix(in srgb, #000 65%, ${colors.background})`
  const variables: Record<string, string> = {
    '--foreground': colors.foreground,
    '--base': colors.background,
    '--accent': accents[p.accent] ?? p.accent,
    '--chrome': chrome,
    '--panel': mix(4.7 + p.contrast * 0.05),
    '--raised': mix(4.4 + p.contrast * 0.1),
    '--control': mix(8 + p.contrast * 0.1),
    '--hover': mix(6 + p.contrast * 0.1),
    '--text-secondary': mix(76 + p.contrast * 0.15),
    '--muted': mix(57 + p.contrast * 0.25),
    '--line': mix(7.8 + p.contrast * 0.12),
    '--edge': mix(12 + p.contrast * 0.15),
    '--interface-size': p.interfaceSize + 'px',
    '--content-size': p.contentSize + 'px',
    '--code-size': p.codeSize + 'px',
  }
  for (const [key, value] of Object.entries(variables)) root.style.setProperty(key, value)
  root.style.colorScheme = mode
  return reduced
}

export function cachedAppearance(account: string) {
  try {
    const raw = localStorage.getItem('clara.appearance.' + account)
    if (raw) return parseAppearance(JSON.parse(raw))
  } catch {
    /* Ignore an obsolete or unavailable cache. */
  }
  const a = defaultAppearance()
  try {
    const legacyOwner = localStorage.getItem('clara.appearance-legacy-owner')
    if (legacyOwner && legacyOwner !== account) return a
    const mode = localStorage.getItem('clara.theme')
    const accent = localStorage.getItem('clara.accent')
    if (mode && ['system', 'dark', 'light'].includes(mode)) a.mode = mode
    if (accent && Object.hasOwn(accents, accent)) a.shared!.accent = accent
    if (mode || accent) localStorage.setItem('clara.appearance-legacy-owner', account)
  } catch {
    /* Defaults remain usable without storage. */
  }
  return a
}
