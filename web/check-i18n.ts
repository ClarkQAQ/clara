import { catalogs } from './src/shared/i18n/catalog'

function parameters(tag: string, text: string) {
  if (!text?.trim()) throw new Error(`Empty translation for ${tag}`)
  const names = new Set<string>()
  const rest = text.replace(/\{([a-zA-Z_]\w*)\}/g, (_, name) => {
    names.add(name)
    return ''
  })
  if (/[{}]/.test(rest)) throw new Error(`Invalid placeholder in ${tag}`)
  return [...names].sort().join(',')
}

const tags = new Set<string>()
for (const catalog of Object.values(catalogs)) {
  for (const [tag, pair] of Object.entries(catalog)) {
    if (!/^[a-z]\w*(\.[a-z]\w*)+$/.test(tag)) throw new Error(`Invalid tag ${tag}`)
    if (tags.has(tag)) throw new Error(`Duplicate tag ${tag}`)
    tags.add(tag)
    if (pair.length !== 2) throw new Error(`Expected Chinese and English translations for ${tag}`)
    const [zh, en] = pair
    const expected = parameters(tag, zh)
    if (typeof en !== 'string' && !expected.split(',').includes('count')) {
      throw new Error(`Missing {count} for ${tag}`)
    }
    for (const text of typeof en === 'string' ? [en] : [en.one, en.other]) {
      if (parameters(tag, text) !== expected) throw new Error(`Mismatched placeholders in ${tag}`)
    }
  }
}
console.log(`Checked ${tags.size} bilingual messages`)
