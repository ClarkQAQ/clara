// Package audio reads PCM audio shared by speech providers.
package audio

import (
	"encoding/binary"
	"errors"
)

// WAV holds signed 16-bit interleaved PCM.
type WAV struct {
	PCM        []byte
	SampleRate int
	Channels   int
}

// InspectWAV reads mono or stereo PCM without copying the sample data.
func InspectWAV(data []byte) (WAV, error) {
	if len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return WAV{}, errors.New("not a RIFF WAVE file")
	}
	var (
		format      uint16
		channels    uint16
		sampleRate  uint32
		bits        uint16
		foundFormat bool
		pcm         []byte
	)
	for offset := 12; offset+8 <= len(data); {
		id := string(data[offset : offset+4])
		size := int(binary.LittleEndian.Uint32(data[offset+4 : offset+8]))
		offset += 8
		if size < 0 || size > len(data)-offset {
			return WAV{}, errors.New("truncated WAV chunk")
		}
		chunk := data[offset : offset+size]
		switch id {
		case "fmt ":
			if len(chunk) < 16 {
				return WAV{}, errors.New("short WAV format chunk")
			}
			format = binary.LittleEndian.Uint16(chunk[0:2])
			channels = binary.LittleEndian.Uint16(chunk[2:4])
			sampleRate = binary.LittleEndian.Uint32(chunk[4:8])
			bits = binary.LittleEndian.Uint16(chunk[14:16])
			foundFormat = true
		case "data":
			pcm = chunk
		}
		offset += size
		if size%2 == 1 {
			offset++
		}
	}
	if !foundFormat {
		return WAV{}, errors.New("WAV has no format chunk")
	}
	if format != 1 || channels < 1 || channels > 2 || bits != 16 {
		return WAV{}, errors.New("WAV must be mono or stereo 16-bit PCM")
	}
	if sampleRate == 0 {
		return WAV{}, errors.New("WAV has an invalid sample rate")
	}
	if pcm == nil {
		return WAV{}, errors.New("WAV has no data chunk")
	}
	if len(pcm)%(2*int(channels)) != 0 {
		return WAV{}, errors.New("WAV data is not frame aligned")
	}
	return WAV{PCM: pcm, SampleRate: int(sampleRate), Channels: int(channels)}, nil
}

// Mono returns interleaved PCM16 mixed down to one channel.
func (w WAV) Mono() []byte {
	if w.Channels == 1 {
		return w.PCM
	}
	out := make([]byte, len(w.PCM)/2)
	for i := 0; i < len(w.PCM); i += 4 {
		left := int16(binary.LittleEndian.Uint16(w.PCM[i:]))
		right := int16(binary.LittleEndian.Uint16(w.PCM[i+2:]))
		binary.LittleEndian.PutUint16(out[i/2:], uint16((int32(left)+int32(right))/2))
	}
	return out
}
