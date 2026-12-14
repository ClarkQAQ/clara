package speech

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"time"
)

const wavHeaderBytes = 44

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
	if uint64(len(pcm))+wavHeaderBytes > uint64(^uint32(0)) {
		return nil, errors.New("PCM is too large for a WAV file")
	}
	output := make([]byte, wavHeaderBytes+len(pcm))
	copy(output[0:4], "RIFF")
	binary.LittleEndian.PutUint32(output[4:8], uint32(len(output)-8))
	copy(output[8:12], "WAVE")
	copy(output[12:16], "fmt ")
	binary.LittleEndian.PutUint32(output[16:20], 16)
	binary.LittleEndian.PutUint16(output[20:22], 1)
	binary.LittleEndian.PutUint16(output[22:24], 1)
	binary.LittleEndian.PutUint32(output[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(output[28:32], uint32(sampleRate*2))
	binary.LittleEndian.PutUint16(output[32:34], 2)
	binary.LittleEndian.PutUint16(output[34:36], 16)
	copy(output[36:40], "data")
	binary.LittleEndian.PutUint32(output[40:44], uint32(len(pcm)))
	copy(output[wavHeaderBytes:], pcm)
	return output, nil
}

// WAV holds signed 16-bit interleaved PCM.
type WAV struct {
	PCM        []byte
	SampleRate int
	Channels   int
}

// DecodeWAV reads the mono 16-bit PCM Clara accepts for voice messages.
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
