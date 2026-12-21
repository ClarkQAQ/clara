const alphabet = '0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz#$%*+,-.:;=?@[]^_{|}~'

function linear(value: number) {
  const v = value / 255
  return v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4
}

function srgb(value: number) {
  const v = Math.min(1, Math.max(value, 0))
  return Math.round(255 * (v <= 0.0031308 ? 12.92 * v : 1.055 * v ** (1 / 2.4) - 0.055))
}

function basis(size: number, count: number) {
  return Array.from({length: count}, (_, i) =>
    Array.from({length: size}, (_, x) => Math.cos(Math.PI * x * i / size)))
}

export function decodeBlurHash(hash: string, width: number, height: number) {
  const size = alphabet.indexOf(hash[0])
  if (size < 0 || size > 80) return
  const nx = size % 9 + 1
  const ny = Math.floor(size / 9) + 1
  if (hash.length !== 4 + 2 * nx * ny) return
  const digits = hash.split('').map(c => alphabet.indexOf(c))
  if (digits.includes(-1)) return

  const dc = digits.slice(2, 6).reduce((acc, digit) => acc * 83 + digit, 0)
  if (dc > 0xffffff) return
  const colors = [[linear(dc >> 16), linear((dc >> 8) & 255), linear(dc & 255)]]
  const peak = (digits[1] + 1) / 166
  function ac(digit: number) {
    const v = (digit - 9) / 9
    return v * Math.abs(v) * peak
  }
  for (let i = 6; i < digits.length; i += 2) {
    const code = digits[i] * 83 + digits[i + 1]
    if (code >= 19 ** 3) return
    colors.push([ac(Math.floor(code / 361)), ac(Math.floor(code / 19) % 19), ac(code % 19)])
  }

  const dx = basis(width, nx)
  const dy = basis(height, ny)
  const pixels = new Uint8ClampedArray(width * height * 4)
  let offset = 0
  for (let y = 0; y < height; y++) {
    for (let x = 0; x < width; x++) {
      let r = 0, g = 0, b = 0
      for (let j = 0; j < ny; j++) {
        for (let i = 0; i < nx; i++) {
          const weight = dx[i][x] * dy[j][y]
          const color = colors[j * nx + i]
          r += color[0] * weight
          g += color[1] * weight
          b += color[2] * weight
        }
      }
      pixels[offset++] = srgb(r)
      pixels[offset++] = srgb(g)
      pixels[offset++] = srgb(b)
      pixels[offset++] = 255
    }
  }
  return pixels
}
