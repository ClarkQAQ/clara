package asr

import (
	"bytes"
	"io"

	"github.com/thesyncim/gopus/container/ogg"

	"clara/internal/speech"
)

type Audio struct {
	name       string
	data       []byte
	maxSeconds int
}

// Parse checks the actual recording before a charge is reserved. The provider
// reports the billable duration independently.
func Parse(data []byte, maxBytes, maxSeconds int) (Audio, error) {
	if len(data) > maxBytes {
		return Audio{}, ErrTooLarge
	}
	if bytes.HasPrefix(data, []byte("OggS")) {
		end, skip, err := opusRange(data)
		if err != nil {
			return Audio{}, err
		}
		if (end-skip-1)/48000 >= uint64(maxSeconds) {
			return Audio{}, ErrTooLong
		}
		return Audio{"speech.ogg", data, maxSeconds}, nil
	}
	wav, err := inspectWAV(data)
	if err != nil {
		return Audio{}, err
	}
	if (len(wav.PCM)-1)/(wav.SampleRate*wav.Channels*2) >= maxSeconds {
		return Audio{}, ErrTooLong
	}
	return Audio{"speech.wav", data, maxSeconds}, nil
}

func inspectWAV(data []byte) (speech.WAV, error) {
	wav, err := speech.InspectWAV(data)
	if err != nil || len(wav.PCM) == 0 {
		return speech.WAV{}, ErrInvalid
	}
	switch wav.SampleRate {
	case 8000, 16000, 22050, 24000, 32000, 44100, 48000:
	default:
		return speech.WAV{}, ErrInvalid
	}
	return wav, nil
}

func opusRange(data []byte) (uint64, uint64, error) {
	reader, err := ogg.NewReader(bytes.NewReader(data))
	if err != nil || reader.Channels() < 1 || reader.Channels() > 2 {
		return 0, 0, ErrInvalid
	}
	for {
		_, _, err := reader.ReadPacket()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, 0, ErrInvalid
		}
	}
	// Ogg Opus granules count 48 kHz samples, including decoder pre-skip.
	end, skip := reader.GranulePos(), uint64(reader.PreSkip())
	if end <= skip {
		return 0, 0, ErrInvalid
	}
	return end, skip, nil
}
