// Durations in the client limits RPC are milliseconds.
export const webTimeouts = {
  http_timeout: 60000,
  upload_idle_timeout: 60000,
  web_signer_timeout: 25000,
  web_signer_auth_timeout: 45000,
}

export function applyWebTimeouts(limits: Record<string, bigint>) {
  if (limits.http_timeout !== undefined && limits.upload_idle_timeout === undefined) {
    webTimeouts.upload_idle_timeout = Number(limits.http_timeout)
  }
  for (const key of Object.keys(webTimeouts) as Array<keyof typeof webTimeouts>) {
    if (limits[key] !== undefined) webTimeouts[key] = Number(limits[key])
  }
}
