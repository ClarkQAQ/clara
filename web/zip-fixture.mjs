import { crc32 } from 'node:zlib'

export function zipFixture(entries) {
  const bodies = [], directory = []
  let offset = 0, directorySize = 0
  for (const [filename, data] of Object.entries(entries)) {
    const name = Buffer.from(filename)
    const body = Buffer.from(data)
    const checksum = crc32(body)
    const local = Buffer.alloc(30), central = Buffer.alloc(46)
    local.writeUInt32LE(0x04034b50)
    local.writeUInt16LE(20, 4)
    local.writeUInt16LE(0x800, 6)
    local.writeUInt32LE(checksum, 14)
    local.writeUInt32LE(body.length, 18)
    local.writeUInt32LE(body.length, 22)
    local.writeUInt16LE(name.length, 26)
    central.writeUInt32LE(0x02014b50)
    local.copy(central, 6, 4, 28)
    central.writeUInt32LE(offset, 42)
    bodies.push(local, name, body)
    directory.push(central, name)
    offset += local.length + name.length + body.length
    directorySize += central.length + name.length
  }
  const end = Buffer.alloc(22)
  end.writeUInt32LE(0x06054b50)
  end.writeUInt16LE(directory.length / 2, 8)
  end.writeUInt16LE(directory.length / 2, 10)
  end.writeUInt32LE(directorySize, 12)
  end.writeUInt32LE(offset, 16)
  return Buffer.concat([...bodies, ...directory, end])
}
