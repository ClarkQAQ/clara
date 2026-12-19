class DictationProcessor extends AudioWorkletProcessor {
  process([channels]) {
    if (channels[0]) this.port.postMessage(channels[0])
    return true
  }
}

registerProcessor('clara-dictation', DictationProcessor)
