package asr

import (
	"bytes"
	"context"
	"encoding/binary"

	"github.com/thesyncim/gopus"
	"github.com/thesyncim/gopus/container/ogg"

	"clara/internal/speech"
)

// DeepSeek accepts complete recordings up to 8 MiB and 120 seconds per upload.
// https://api-docs.deepseek.com/zh-cn/guides/asr/
const (
	deepSeekBytes   = 8 << 20
	deepSeekSeconds = 120
)

// Segments preserves the original recording when it fits. Longer recordings are
// delivered in sample order as mono WAV, matching the provider's left-channel input.
func Segments(ctx context.Context, data []byte, maxBytes, maxSeconds int, emit func(Audio, int64) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	maxBytes, maxSeconds = min(maxBytes, deepSeekBytes), min(maxSeconds, deepSeekSeconds)
	if audio, err := Parse(data, maxBytes, maxSeconds); err == nil {
		return emit(audio, 0)
	} else if err != ErrTooLarge && err != ErrTooLong {
		return err
	}
	if maxBytes < speech.WAVHeaderBytes+2 {
		return ErrTooLarge
	}
	writer := segmentWriter{emit: emit, seconds: maxSeconds, bytes: maxBytes}
	if bytes.HasPrefix(data, []byte("OggS")) {
		if err := writer.decodeOpus(ctx, data); err != nil {
			return err
		}
	} else {
		wav, err := inspectWAV(data)
		if err != nil {
			return err
		}
		writer.start(wav.SampleRate)
		for i := 0; i < len(wav.PCM); i += wav.Channels * 2 {
			if err := writer.append(ctx, binary.LittleEndian.Uint16(wav.PCM[i:])); err != nil {
				return err
			}
		}
	}
	return writer.flush(ctx)
}

type segmentWriter struct {
	seconds, bytes, rate int
	offset               int64
	pcm                  []byte
	emit                 func(Audio, int64) error
}

func (w *segmentWriter) start(rate int) {
	w.rate = rate
	samples := min((w.bytes-speech.WAVHeaderBytes)/2, rate*w.seconds)
	w.pcm = make([]byte, 0, 2*samples)
}

func (w *segmentWriter) append(ctx context.Context, sample uint16) error {
	w.pcm = binary.LittleEndian.AppendUint16(w.pcm, sample)
	if len(w.pcm) == cap(w.pcm) {
		return w.flush(ctx)
	}
	return nil
}

func (w *segmentWriter) flush(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(w.pcm) == 0 {
		return nil
	}
	chunk, err := speech.EncodeWAV(w.pcm, w.rate)
	if err != nil {
		return err
	}
	if err := w.emit(Audio{"speech.wav", chunk, w.seconds}, w.offset*1000/int64(w.rate)); err != nil {
		return err
	}
	w.offset += int64(len(w.pcm) / 2)
	w.pcm = w.pcm[:0]
	return nil
}

func (w *segmentWriter) decodeOpus(ctx context.Context, data []byte) error {
	end, skip, err := opusRange(data)
	if err != nil {
		return err
	}
	stream, err := ogg.NewReader(bytes.NewReader(data))
	if err != nil {
		return ErrInvalid
	}
	const rate = 48000
	channels := int(stream.Channels())
	config := gopus.DefaultDecoderConfig(rate, channels)
	decoder, err := gopus.NewDecoder(config)
	if err != nil {
		return ErrInvalid
	}
	frame := make([]int16, config.MaxPacketSamples*channels)
	w.start(rate)
	var index uint64
	for index < end {
		if err := ctx.Err(); err != nil {
			return err
		}
		packet, _, err := stream.ReadPacket()
		if err != nil || len(packet) == 0 {
			return ErrInvalid
		}
		n, err := decoder.DecodeInt16(packet, frame)
		if err != nil {
			return ErrInvalid
		}
		for i := 0; i < n && index < end; i++ {
			if index >= skip {
				if err := w.append(ctx, uint16(frame[i*channels])); err != nil {
					return err
				}
			}
			index++
		}
	}
	return nil
}
