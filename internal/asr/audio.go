package asr

import (
	"bytes"
	"io"

	"github.com/thesyncim/gopus/container/ogg"

	"clara/internal/speech"
)

type Audio struct {
	name string
	data []byte
}

// Parse checks the actual recording before a charge is reserved. The provider
// reports the billable duration independently.
func Parse(data []byte) (Audio, error) {
	if len(data) > MaxFileBytes {
		return Audio{}, ErrTooLarge
	}
	if bytes.HasPrefix(data, []byte("OggS")) {
		if err := checkOpus(data); err != nil {
			return Audio{}, err
		}
		return Audio{"speech.ogg", data}, nil
	}
	wav, err := speech.InspectWAV(data)
	if err != nil || len(wav.PCM) == 0 {
		return Audio{}, ErrInvalid
	}
	switch wav.SampleRate {
	case 8000, 16000, 22050, 24000, 32000, 44100, 48000:
	default:
		return Audio{}, ErrInvalid
	}
	if len(wav.PCM) > maxSeconds*wav.SampleRate*wav.Channels*2 {
		return Audio{}, ErrTooLong
	}
	return Audio{"speech.wav", data}, nil
}

func checkOpus(data []byte) error {
	reader, err := ogg.NewReader(bytes.NewReader(data))
	if err != nil || reader.Channels() < 1 || reader.Channels() > 2 {
		return ErrInvalid
	}
	for {
		_, _, err := reader.ReadPacket()
		if err == io.EOF {
			break
		}
		if err != nil {
			return ErrInvalid
		}
	}
	// Ogg Opus granules count 48 kHz samples, including decoder pre-skip.
	end, skip := reader.GranulePos(), uint64(reader.PreSkip())
	if end <= skip {
		return ErrInvalid
	}
	if end-skip > maxSeconds*48000 {
		return ErrTooLong
	}
	return nil
}
