import type { CredentialDraft } from '../../../../web/src/shared/ui/forms/credential-line'

export const pricePattern = String.raw`(0|[1-9][0-9]{0,11})(\.[0-9]{1,8})?`

export function channelModels(models: string[], protocols: string[], overrides: Record<string, string> = {}) {
  const selected = new Set(models)
  const valid = protocols.length > 1
    ? Object.entries(overrides).filter(([model, protocol]) => selected.has(model) && protocols.includes(protocol))
    : []
  return {models: [...selected], protocols, modelProtocols: {overrides: Object.fromEntries(valid)}}
}

export type ChannelKeyDraft = CredentialDraft & {
  row: string
  id: string
  hasSecret: boolean
  oauthDraft?: string
  accountId?: string
  reauthRequired?: boolean
}

export function needsCodexLogin(key: Pick<ChannelKeyDraft, 'hasSecret' | 'oauthDraft' | 'reauthRequired'>) {
  return key.reauthRequired || (!key.hasSecret && !key.oauthDraft)
}

export function channelCredentials(keys: ChannelKeyDraft[], headers: CredentialDraft[]) {
  return {
    keys: keys.map(key => ({id: key.id, name: key.name.trim(), enabled: !!key.enabled, secret: key.value, oauthDraft: key.oauthDraft})),
    headers: headers.map(header => ({name: header.name.trim(), value: header.value ?? (header.stored ? undefined : '')})),
  }
}

export function selectModels(selected: Set<string>, models: string[], checked: boolean) {
  const next = new Set(selected)
  for (const model of models) {
    if (checked) next.add(model)
    else next.delete(model)
  }
  return next
}
