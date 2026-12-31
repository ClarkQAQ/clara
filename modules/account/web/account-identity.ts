import { t } from '../../../web/src/shared/i18n'
import { npubEncode } from 'nostr-tools/nip19'
import type { Account } from '../../../web/src/rpc/cloud/v1/accounts_pb'
import type { AccountReference } from '../../../web/src/rpc/cloud/v1/observability_pb'

export function nostrIdentity(pubkey: string) {
  return /^[0-9a-f]{64}$/.test(pubkey) ? npubEncode(pubkey) : pubkey
}

export function accountIdentity(account: Account) {
  return account.email || nostrIdentity(account.nostrPubkey) || account.id
}

export function defaultAccountName(account: Account, email = account.email) {
  const separator = email.lastIndexOf('@')
  if (separator > 0) return email.slice(0, separator)
  return account.nostrPubkey.slice(0, 8) || account.id.slice(-8)
}

export function accountName(account: Account) {
  return account.effectiveDisplayName || account.displayName.trim() || defaultAccountName(account)
}

export function accountNameWithIdentity(account: Account) {
  const name = accountName(account)
  const identity = accountIdentity(account)
  return name === identity ? name : name + ' · ' + identity
}

export function accountReferenceLabel(account: AccountReference) {
  return account.labelIsPlaceholder ? t('shared.deletedAccount') : account.label
}

const graphemes = new Intl.Segmenter(undefined, {granularity: 'grapheme'})

export function accountInitials(name: string, count = 1) {
  const initials: string[] = []
  for (const {segment} of graphemes.segment(name)) {
    if (initials.length === count) break
    initials.push(segment)
  }
  return initials.join('').toLocaleUpperCase()
}
