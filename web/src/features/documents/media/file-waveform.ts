export function waveformPeaks(audio: Pick<AudioBuffer, 'length' | 'numberOfChannels' | 'getChannelData'>, bars: number) {
  const peaks = new Float32Array(bars)
  for (let channel = 0; channel < audio.numberOfChannels; channel++) {
    const samples = audio.getChannelData(channel)
    for (let i = 0; i < samples.length; i++) {
      const bar = Math.floor(i * bars / samples.length)
      peaks[bar] = Math.max(peaks[bar], Math.abs(samples[i]))
    }
  }
  const maximum = Math.max(...peaks)
  return maximum ? Array.from(peaks, peak => peak / maximum) : Array.from(peaks)
}

export function mediaTime(seconds: number) {
  const elapsed = Number.isFinite(seconds) && seconds > 0 ? Math.floor(seconds) : 0
  const hours = Math.floor(elapsed / 3600)
  const minutes = Math.floor(elapsed / 60) % 60
  const remainder = String(elapsed % 60).padStart(2, '0')
  return hours ? `${hours}:${String(minutes).padStart(2, '0')}:${remainder}` : `${String(minutes).padStart(2, '0')}:${remainder}`
}
