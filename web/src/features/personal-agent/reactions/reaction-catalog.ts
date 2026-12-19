import { Car, Cat, Clock, Coffee, FaceSlightlySmiling, Flag, Hand, Hash, Lightbulb, Medal } from 'lucide-react'
import catalogUrl from './emoji-catalog.zh-CN.json?url'

export type EmojiEntry = { emoji: string; name: string; keywords: string[] }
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
  {emoji: '🩷', name: '爱心', keywords: []},
  {emoji: '👍', name: '赞', keywords: []},
  {emoji: '👎', name: '踩', keywords: []},
  {emoji: '‼️', name: '双感叹号', keywords: []},
  {emoji: '😂', name: '笑哭', keywords: []},
  {emoji: '✔️', name: '对勾', keywords: []},
]

export const recommendedReactions = [
  ...quickReactions,
  {emoji: '👀', name: '眼睛', keywords: []},
  {emoji: '🔥', name: '火焰', keywords: []},
]

export const recentGroup = 'recent'
export const defaultGroup = 'Smileys & Emotion'
const recentLimit = 24
export const categories: Record<string, {label: string; icon: typeof Clock}> = {
  [recentGroup]: {label: '最近使用', icon: Clock},
  'Smileys & Emotion': {label: '笑脸与情感', icon: FaceSlightlySmiling},
  'People & Body': {label: '人物与身体', icon: Hand},
  'Animals & Nature': {label: '动物与自然', icon: Cat},
  'Food & Drink': {label: '食物与饮料', icon: Coffee},
  'Travel & Places': {label: '旅行与地点', icon: Car},
  Activities: {label: '活动', icon: Medal},
  Objects: {label: '物品', icon: Lightbulb},
  Symbols: {label: '符号', icon: Hash},
  Flags: {label: '旗帜', icon: Flag},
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
