package audio

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"time"
)

const WAVHeaderBytes = 44

// PCMDuration reports the playback length of signed 16-bit little-endian mono
// PCM at one sample rate.
func PCMDuration(audioBytes int64, sampleRate int) time.Duration {
	if audioBytes <= 0 || sampleRate <= 0 {
		return 0
	}
	seconds := float64(audioBytes) / float64(sampleRate*2)
	return time.Duration(seconds * float64(time.Second))
}

// EncodeWAV wraps headerless mono 16-bit PCM in a standard RIFF WAVE file.
func EncodeWAV(pcm []byte, sampleRate int) ([]byte, error) {
	if len(pcm)%2 != 0 {
		return nil, errors.New("PCM byte length must be even")
	}
	if sampleRate <= 0 || sampleRate > int(^uint32(0)>>1) {
		return nil, fmt.Errorf("invalid sample rate %d", sampleRate)
	}
	if uint64(len(pcm))+WAVHeaderBytes > uint64(^uint32(0)) {
		return nil, errors.New("PCM is too large for a WAV file")
	}
	return PCM16WAV(pcm, sampleRate, 1)
}

// PCM16WAV writes interleaved 16-bit PCM, padding an incomplete final sample
// with a zero byte. Use EncodeWAV for strict mono input.
func PCM16WAV(pcm []byte, sampleRate, channels int) ([]byte, error) {
	if sampleRate <= 0 || channels <= 0 {
		return nil, errors.New("voice: invalid WAV format")
	}
	dataSize := len(pcm) + len(pcm)%2
	output := make([]byte, WAVHeaderBytes+dataSize)
	copy(output[0:4], "RIFF")
	binary.LittleEndian.PutUint32(output[4:8], uint32(len(output)-8))
	copy(output[8:12], "WAVE")
	copy(output[12:16], "fmt ")
	binary.LittleEndian.PutUint32(output[16:20], 16)
	binary.LittleEndian.PutUint16(output[20:22], 1)
	binary.LittleEndian.PutUint16(output[22:24], uint16(channels))
	binary.LittleEndian.PutUint32(output[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(output[28:32], uint32(sampleRate*channels*2))
	binary.LittleEndian.PutUint16(output[32:34], uint16(channels*2))
	binary.LittleEndian.PutUint16(output[34:36], 16)
	copy(output[36:40], "data")
	binary.LittleEndian.PutUint32(output[40:44], uint32(dataSize))
	copy(output[WAVHeaderBytes:], pcm)
	return output, nil
}

// DecodeWAV decodes a mono 16-bit PCM WAV file into a standalone buffer.
func DecodeWAV(data []byte) (WAV, error) {
	wav, err := InspectWAV(data)
	if err != nil {
		return WAV{}, err
	}
	if wav.Channels != 1 {
		return WAV{}, errors.New("voice WAV must be mono 16-bit PCM")
	}
	wav.PCM = bytes.Clone(wav.PCM)
	return wav, nil
}
