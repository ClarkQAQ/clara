const libraryID = /^libfile_[0-7][0-9a-hjkmnp-tv-z]{25}$/

export function libraryFileID(value: string | null | undefined) {
  return value && libraryID.test(value) ? value : undefined
}

export function libraryFilePathID(path: string) {
  return libraryFileID(/^\/mnt\/files\/([^/]+)(?:\/|$)/.exec(path)?.[1])
}
