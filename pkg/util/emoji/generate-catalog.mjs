// Run explicitly with bun pkg/util/emoji/generate-catalog.mjs to update the vendored Unicode data.
import { writeFile } from 'node:fs/promises'

const unicode = 'https://www.unicode.org/Public/18.0.0/emoji/emoji-test.txt'
const cldr = 'https://raw.githubusercontent.com/unicode-org/cldr-json/49.0.0/cldr-json'

async function fetchFile(url) {
  const response = await fetch(url)
  if (!response.ok) throw new Error(`${url} returned ${response.status}`)
  return response
}

async function annotations(locale, derived) {
  const name = derived ? 'annotationsDerived' : 'annotations'
  const directory = derived ? 'cldr-annotations-derived-full' : 'cldr-annotations-full'
  const response = await fetchFile(`${cldr}/${directory}/${name}/${locale}/annotations.json`)
  return (await response.json())[name].annotations
}

const [source, zh, en, derivedZh, derivedEn, license] = await Promise.all([
  fetchFile(unicode).then(response => response.text()),
  annotations('zh', false), annotations('en', false),
  annotations('zh', true), annotations('en', true),
  fetchFile('https://www.unicode.org/license.txt').then(response => response.text()),
])

const groups = []
const preferred = new Map()
const variants = []
let group
for (const line of source.split('\n')) {
  if (line.startsWith('# group: ')) {
    const id = line.slice('# group: '.length)
    group = {id, entries: []}
    if (id !== 'Component') groups.push(group)
    continue
  }
  const match = line.match(/^([A-F0-9 ]+)\s*;\s*(\S+)\s*#\s*\S+\s+E[\d.]+\s+(.+)$/)
  if (!match || !group || group.id === 'Component') continue
  const [, points, qualification, englishName] = match
  const emoji = String.fromCodePoint(...points.trim().split(/ +/).map(point => parseInt(point, 16)))
  const key = emoji.replaceAll('\ufe0f', '')
  if (qualification !== 'fully-qualified') {
    variants.push([emoji, key])
    continue
  }
  if (preferred.has(key)) throw new Error(`Ambiguous emoji sequence ${key}`)
  preferred.set(key, emoji)
  const chinese = zh[key] ?? derivedZh[key]
  const english = en[key] ?? derivedEn[key]
  const name = chinese?.tts?.[0] ?? englishName
  // The picker uses the first keyword as the English display name.
  const keywords = [...new Set([englishName, ...(english?.default ?? []), ...(chinese?.default ?? [])])]
    .filter((keyword, index) => index === 0 || keyword !== name)
  group.entries.push({emoji, name, keywords})
}

const aliases = Object.fromEntries(variants.map(([variant, key]) => {
  const emoji = preferred.get(key)
  if (!emoji) throw new Error(`Missing fully qualified emoji for ${variant}`)
  return [variant, emoji]
}))
if (groups.length !== 9 || preferred.size < 3000) throw new Error('Incomplete emoji catalog')

const encodedGroups = groups.map(({id, entries}) => {
  const rows = entries.map(entry => JSON.stringify(entry)).join(',\n')
  return `{"id":${JSON.stringify(id)},"entries":[\n${rows}\n]}`
})
const encodedAliases = JSON.stringify(aliases, null, 2)
const catalog = `{"emoji":${JSON.stringify([...preferred.values()], null, 2)},"aliases":${encodedAliases}}\n`
const pickerCatalog = `{"groups":[\n${encodedGroups.join(',\n')}\n],"aliases":${encodedAliases}}\n`
await writeFile(new URL('catalog.json', import.meta.url), catalog)
await writeFile(new URL('../../../web/src/features/personal-agent/reactions/emoji-catalog.json', import.meta.url), pickerCatalog)
await writeFile(new URL('LICENSE', import.meta.url), license)
