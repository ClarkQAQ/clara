import { npubEncode } from 'nostr-tools/nip19'
import type { Account } from '../../rpc/cloud/v1/accounts_pb'

export function nostrIdentity(pubkey: string) {
  return /^[0-9a-f]{64}$/.test(pubkey) ? npubEncode(pubkey) : pubkey
}

export function accountIdentity(account: Account) {
  return account.email || nostrIdentity(account.nostrPubkey) || account.id
}

export function accountName(account: Account) {
  return account.effectiveDisplayName || account.displayName.trim() || accountIdentity(account)
}

export function accountInitials(account: Account) {
  return (account.email || account.displayName || account.nostrPubkey || account.id).slice(0, 2).toUpperCase()
}
