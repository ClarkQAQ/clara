import { t } from '../../../web/src/shared/i18n'
import { Share2, UsersRound } from 'lucide-react'
import type { LibraryNode } from './library-nodes'
import './library-name.css'

export function LibraryName({name, sharing}: Pick<LibraryNode, 'name' | 'sharing'>) {
  const incoming = sharing === 'incoming'
  const Icon = incoming ? UsersRound : Share2
  const label = incoming ? t('library.sharedWithYou') : t('library.shared')
  return <span className="library-name">
    <span className="node-name">{name}</span>
    {sharing && <span className="library-share-icon" role="img" aria-label={label} title={label}>
      <Icon aria-hidden="true" />
    </span>}
  </span>
}
