package asr

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"

	"github.com/thesyncim/gopus"
	"github.com/thesyncim/gopus/container/ogg"

	wave "clara/pkg/tool/audio"
)

// DeepSeek accepts complete recordings up to 8 MiB and 120 seconds per upload.
// https://api-docs.deepseek.com/zh-cn/guides/asr/
const (
	deepSeekBytes   = 8 << 20
	deepSeekSeconds = 120
)

// Segments applies provider constraints after the channel's batch settings.
// audio.cpp accepts WAV, including for short Opus files.
func Segments(ctx context.Context, provider string, data []byte, maxBytes, maxSeconds int, emit func(Audio, int64) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if provider == "deepseek" {
		maxBytes, maxSeconds = min(maxBytes, deepSeekBytes), min(maxSeconds, deepSeekSeconds)
		if audio, err := Parse(data, maxBytes, maxSeconds); err == nil {
			return emit(audio, 0)
		} else if !errors.Is(err, ErrTooLarge) && !errors.Is(err, ErrTooLong) {
			return err
		}
	}
	if maxBytes < wave.WAVHeaderBytes+2 {
		return ErrTooLarge
	}
	writer := segmentWriter{emit: emit, seconds: maxSeconds, bytes: maxBytes}
	if provider == "audiocpp" {
		writer.rate = LiveRate
	}
	if bytes.HasPrefix(data, []byte("OggS")) {
		if err := writer.decodeOpus(ctx, data); err != nil {
			return err
		}
	} else {
		wav, err := inspectWAV(data)
		if err != nil {
			return err
		}
		if len(data) <= maxBytes && wav.SampleRate == writer.rate && wav.Channels == 1 && (len(wav.PCM)-1)/2/wav.SampleRate < maxSeconds {
			return emit(Audio{"speech.wav", data, maxSeconds}, 0)
		}
		writer.start(wav.SampleRate)
		for i := 0; i < len(wav.PCM); i += wav.Channels * 2 {
			if err := writer.append(ctx, binary.LittleEndian.Uint16(wav.PCM[i:])); err != nil {
				return err
			}
		}
	}
	if writer.weight > 0 {
		if err := writer.write(ctx, uint16(writer.sum/writer.weight)); err != nil {
			return err
		}
	}
	return writer.flush(ctx)
}

type segmentWriter struct {
	seconds, bytes, rate   int
	inputRate, weight, sum int
	offset                 int64
	pcm                    []byte
	emit                   func(Audio, int64) error
}

// PCMBytes returns a whole-sample mono PCM16 batch without overflowing
// the duration product for large configured limits.
func PCMBytes(maxBytes, maxSeconds, rate int) int {
	samples := maxBytes / 2
	if samples/rate >= maxSeconds {
		samples = maxSeconds * rate
	}
	return samples * 2
}

func (w *segmentWriter) start(rate int) {
	if w.rate == 0 {
		w.rate = rate
	}
	w.inputRate = rate
	w.bytes = PCMBytes(w.bytes-wave.WAVHeaderBytes, w.seconds, w.rate)
}

func (w *segmentWriter) append(ctx context.Context, sample uint16) error {
	if w.inputRate == w.rate {
		return w.write(ctx, sample)
	}
	// Integrate each input sample over output intervals. Keep the fractional
	// interval across packets and segment boundaries.
	for remaining := w.rate; remaining > 0; {
		span := min(remaining, w.inputRate-w.weight)
		w.sum += int(int16(sample)) * span
		w.weight += span
		remaining -= span
		if w.weight == w.inputRate {
			if err := w.write(ctx, uint16(w.sum/w.weight)); err != nil {
				return err
			}
			w.sum, w.weight = 0, 0
		}
	}
	return nil
}

func (w *segmentWriter) write(ctx context.Context, sample uint16) error {
	w.pcm = binary.LittleEndian.AppendUint16(w.pcm, sample)
	if len(w.pcm) == w.bytes {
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
	chunk, err := wave.EncodeWAV(w.pcm, w.rate)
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
