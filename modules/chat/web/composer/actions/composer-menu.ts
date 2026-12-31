import { t } from '../../../../../web/src/shared/i18n'

export type ComposerSearchPriority = 'default' | 'commands' | 'skills'
export const previewSize = 3
export const pageSize = 20

export const sourceLabels = {
  files: 'chat.composer.files',
  chats: 'chat.composer.chats',
  pages: 'chat.composer.pages',
  devices: 'chat.composer.devices',
  skills: 'chat.composer.skills',
} as const
export type ComposerSource = keyof typeof sourceLabels
export type SourceMode = 'preview' | 'list' | 'off'

export function sourceMode(priority: ComposerSearchPriority, expanded: ComposerSource | undefined, term: string,
  source: ComposerSource): SourceMode {
  if (!term && (source === 'files' || source === 'chats' || source === 'pages')) return 'off'
  if (expanded) return source === expanded ? 'list' : 'off'
  if (priority === 'skills') return source === 'skills' ? 'list' : 'off'
  return priority === 'default' || source === 'skills' ? 'preview' : 'off'
}

const sectionLabels = {
  attachments: 'chat.composer.attachments',
  resources: 'chat.composer.allSources',
  commands: 'common.actions',
  ...sourceLabels,
} as const
type Section = keyof typeof sectionLabels
const sectionOrder: Record<ComposerSearchPriority, Section[]> = {
  default: ['attachments', 'resources', 'files', 'chats', 'pages', 'devices', 'commands', 'skills'],
  skills: ['skills'],
  commands: ['commands', 'attachments', 'skills'],
}

export function composerMenu<T>(priority: ComposerSearchPriority, sections: Record<Exclude<Section, 'resources'>, T[]>,
  hintText = '', expanded?: ComposerSource) {
  const options: {item: T; row: number}[] = []
  const groups = []
  let rows = 0
  for (const kind of expanded ? [expanded] : sectionOrder[priority]) {
    const items = kind === 'resources' ? [] : sections[kind]
    const hint = kind === 'resources' ? hintText : ''
    if (!items.length && !hint) continue
    const label = expanded || priority === 'skills' ? '' : t(sectionLabels[kind])
    const start = options.length
    const top = rows
    if (label) rows++
    if (hint) rows++
    for (const item of items) options.push({item, row: rows++})
    groups.push({kind, label, hint, top, start, end: options.length})
  }
  return {groups, options, rows}
}
