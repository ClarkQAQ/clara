import { createElement, Fragment, useSyncExternalStore, type ReactNode } from 'react'
import { messages } from './catalog'
import { locale, subscribeLocale, type Locale } from './locale'

export { locale, type Locale } from './locale'

export function useLocale() {
  return useSyncExternalStore(subscribeLocale, locale)
}

type Entry = string | { readonly one?: string; readonly other: string }
type Text<V> = V extends string ? V : V extends { other: infer S extends string } ? S : never
export type Tag = keyof typeof messages
type Fields<S> = S extends `${string}{${infer Key}}${infer Tail}` ? Key | Fields<Tail> : never
type Keys<K extends Tag> = Fields<Text<(typeof messages)[K][0]>>
export type PlainTag = { [K in Tag]: [Keys<K>] extends [never] ? K : never }[Tag]
type Args<K extends Tag, V> = [Keys<K>] extends [never] ? [] : [values: Record<Keys<K>, V>]
type Value = string | number | bigint | boolean | null | undefined
const plurals = new Map<Locale, Intl.PluralRules>()

function template(tag: Tag, count: unknown): string {
  const language = locale()
  const pair = messages[tag]
  const entry: Entry = pair[language === 'en' ? 1 : 0] ?? pair[0]
  if (typeof entry === 'string') return entry
  let rules = plurals.get(language)
  if (!rules) {
    rules = new Intl.PluralRules(language)
    plurals.set(language, rules)
  }
  return rules.select(Number(count)) === 'one' && entry.one ? entry.one : entry.other
}

const placeholder = /\{([A-Za-z_]\w*)\}/g

export function t<K extends Tag>(tag: K, ...args: Args<K, Value>): string {
  const values: Record<string, Value> | undefined = args[0]
  const text = template(tag, values?.count)
  if (!values) return text
  return text.replace(placeholder, (_, key) => {
    const value = values[key]
    return typeof value === 'bigint' ? value.toLocaleString(locale()) : String(value ?? '')
  })
}

export function rich<K extends Tag>(tag: K, ...args: Args<K, ReactNode>): ReactNode {
  const values: Record<string, ReactNode> | undefined = args[0]
  return template(tag, values?.count).split(placeholder).map((part, i) =>
    i % 2 ? createElement(Fragment, { key: i }, values?.[part]) : part)
}
