import { t } from '../../../../web/src/shared/i18n'
import { Car, Cat, Clock, Coffee, FaceSlightlySmiling, Flag, Hand, Hash, Lightbulb, Medal } from 'lucide-react'
import catalogUrl from './emoji-catalog.json?url'

export type EmojiEntry = { emoji: string; name: string; keywords: [] | [englishName: string, ...keywords: string[]] }
type EmojiGroup = { id: string; entries: EmojiEntry[] }
export type EmojiCatalog = { groups: EmojiGroup[]; aliases: Record<string, string> }
let catalogRequest: Promise<EmojiCatalog> | undefined
export function loadCatalog() {
  catalogRequest ??= fetch(catalogUrl).then(response => {
    if (!response.ok) throw new Error('Failed to load the emoji catalog')
    return response.json() as Promise<EmojiCatalog>
  }).catch(error => {
    catalogRequest = undefined
    throw error
  })
  return catalogRequest
}

export const quickReactions: EmojiEntry[] = [
  {emoji: '🩷', get name() { return t('personal.emoji.heart') }, keywords: []},
  {emoji: '👍', get name() { return t('personal.emoji.like') }, keywords: []},
  {emoji: '👎', get name() { return t('personal.emoji.dislike') }, keywords: []},
  {emoji: '‼️', get name() { return t('personal.emoji.exclamation') }, keywords: []},
  {emoji: '😂', get name() { return t('personal.emoji.joy') }, keywords: []},
  {emoji: '✔️', get name() { return t('personal.emoji.check') }, keywords: []},
]

export const recommendedReactions: EmojiEntry[] = [
  ...quickReactions,
  {emoji: '👀', get name() { return t('personal.emoji.eyes') }, keywords: []},
  {emoji: '🔥', get name() { return t('personal.emoji.fire') }, keywords: []},
]

export const recentGroup = 'recent'
export const defaultGroup = 'Smileys & Emotion'
const recentLimit = 24
export const categories: Record<string, {label: string; icon: typeof Clock}> = {
  [recentGroup]: {get label() { return t('personal.emoji.recent') }, icon: Clock},
  'Smileys & Emotion': {get label() { return t('personal.emoji.smileys') }, icon: FaceSlightlySmiling},
  'People & Body': {get label() { return t('personal.emoji.people') }, icon: Hand},
  'Animals & Nature': {get label() { return t('personal.emoji.animals') }, icon: Cat},
  'Food & Drink': {get label() { return t('personal.emoji.food') }, icon: Coffee},
  'Travel & Places': {get label() { return t('personal.emoji.travel') }, icon: Car},
  Activities: {get label() { return t('personal.emoji.activities') }, icon: Medal},
  Objects: {get label() { return t('personal.emoji.objects') }, icon: Lightbulb},
  Symbols: {get label() { return t('personal.emoji.symbols') }, icon: Hash},
  Flags: {get label() { return t('personal.emoji.flags') }, icon: Flag},
}

function recentStorageKey(scope: string) {
  return `clara.recent-reactions.${scope}`
}

export function readRecentReactions(scope?: string): string[] {
  if (!scope) return []
  try {
    const stored: unknown = JSON.parse(localStorage.getItem(recentStorageKey(scope)) ?? '[]')
    if (Array.isArray(stored)) return [...new Set(stored.filter(item => typeof item === 'string'))].slice(0, recentLimit)
  } catch {
    return []
  }
  return []
}

export function rememberClaraReaction(scope: string, emoji: string) {
  if (!emoji) return
  const recent = readRecentReactions(scope)
  try {
    localStorage.setItem(recentStorageKey(scope), JSON.stringify([emoji, ...recent.filter(item => item !== emoji)].slice(0, recentLimit)))
  } catch {
    // The selected reaction is server-backed even when local storage is unavailable.
  }
}
