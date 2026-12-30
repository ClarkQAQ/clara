// Durations in the client limits RPC are milliseconds.
export const webTimeouts = {
  http_timeout: 60000,
  web_signer_timeout: 25000,
  web_signer_auth_timeout: 45000,
}

export function applyWebTimeouts(limits: Record<string, bigint>) {
  for (const key of Object.keys(webTimeouts) as Array<keyof typeof webTimeouts>) {
    if (limits[key] !== undefined) webTimeouts[key] = Number(limits[key])
  }
}
