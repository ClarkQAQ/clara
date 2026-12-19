export const nameOf = (path: string) => path.split('/').at(-1) || path
export const dateTime = (value: bigint | number) => value ? new Date(Number(value)).toISOString() : undefined
