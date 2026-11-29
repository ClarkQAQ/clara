package telegram

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"time"

	"github.com/thesyncim/gopus"
	"github.com/thesyncim/gopus/container/ogg"

	"clara-cloud/internal/channel/wire"
	"clara-cloud/internal/speech"
)

const opusGranuleRate = 48000

func prepareVoice(ctx context.Context, file wire.File) (wire.File, error) {
	var duration time.Duration
	var err error
	if bytes.HasPrefix(file.Body, []byte("OggS")) {
		duration, err = oggVoiceDuration(ctx, file.Body)
	} else {
		wav, wavErr := speech.DecodeWAV(file.Body)
		if wavErr != nil {
			return wire.File{}, fmt.Errorf("Telegram voice requires mono Ogg Opus or 16-bit PCM WAV")
		}
		duration = speech.PCMDuration(int64(len(wav.PCM)), wav.SampleRate)
		file.Body, err = encodeTelegramVoice(ctx, wav)
	}
	if err != nil {
		return wire.File{}, err
	}
	file.Name, file.Mime = mediaFilename(file.Name, ".ogg"), "audio/ogg"
	file.Media = &wire.FileMedia{Duration: duration}
	return file, nil
}

func oggVoiceDuration(ctx context.Context, data []byte) (time.Duration, error) {
	if err := validateOggVoicePages(ctx, data); err != nil {
		return 0, err
	}
	reader, err := ogg.NewReader(bytes.NewReader(data))
	if err != nil || reader.Channels() != 1 || reader.Header.MappingFamily != ogg.MappingFamilyRTP {
		return 0, fmt.Errorf("Telegram voice requires mono Ogg Opus")
	}
	var packet [8192]byte
	var decodedSamples, startGranule, lastGranule uint64
	for ctx.Err() == nil {
		size, granule, err := reader.ReadPacketInto(packet[:])
		if err == io.EOF {
			break
		}
		if err != nil || granule > math.MaxInt64 || granule < lastGranule {
			return 0, fmt.Errorf("invalid Telegram Ogg Opus stream")
		}
		parsed, err := gopus.ParsePacket(packet[:size])
		if err != nil {
			return 0, fmt.Errorf("invalid Telegram Opus packet")
		}
		packetSamples := uint64(parsed.TOC.FrameSize * parsed.FrameCount)
		if decodedSamples == 0 && granule > packetSamples {
			startGranule = granule - packetSamples
		}
		decodedSamples += packetSamples
		if granule-startGranule > decodedSamples {
			return 0, fmt.Errorf("invalid Telegram Opus timestamps")
		}
		lastGranule = granule
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	preSkip := uint64(reader.PreSkip())
	if lastGranule-startGranule <= preSkip {
		return 0, fmt.Errorf("Telegram voice has no audio samples")
	}
	duration := mediaDuration(lastGranule-startGranule-preSkip, opusGranuleRate)
	if duration == 0 {
		return 0, fmt.Errorf("Telegram Opus duration is out of range")
	}
	return duration, nil
}

func validateOggVoicePages(ctx context.Context, data []byte) error {
	// The streaming reader can report EOF after an invalid trailing page. Check
	// every page and its checksum before treating EOF as the playback boundary.
	var serial uint32
	for sequence := uint32(0); len(data) > 0; sequence++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		page, size, err := ogg.ParsePage(data)
		if err != nil || page.Version != 0 || page.PageSequence != sequence ||
			page.IsBOS() != (sequence == 0) || page.IsEOS() != (size == len(data)) {
			return fmt.Errorf("invalid Telegram Ogg Opus page")
		}
		if sequence == 0 {
			serial = page.SerialNumber
		} else if page.SerialNumber != serial {
			return fmt.Errorf("Telegram voice requires a single Ogg Opus stream")
		}
		data = data[size:]
	}
	return nil
}

func encodeTelegramVoice(ctx context.Context, wav speech.WAV) ([]byte, error) {
	switch wav.SampleRate {
	case 8000, 12000, 16000, 24000, 48000:
	default:
		return nil, fmt.Errorf("Telegram voice WAV sample rate must be 8, 12, 16, 24, or 48 kHz")
	}
	if len(wav.PCM) == 0 {
		return nil, fmt.Errorf("Telegram voice has no audio samples")
	}
	encoder, err := gopus.NewEncoder(gopus.EncoderConfig{SampleRate: wav.SampleRate, Channels: 1, Application: gopus.ApplicationVoIP})
	if err != nil {
		return nil, err
	}
	if err := encoder.SetBitrate(24000); err != nil {
		return nil, err
	}
	granuleScale := opusGranuleRate / wav.SampleRate
	lookahead := encoder.Lookahead()
	preSkip := lookahead * granuleScale
	var encoded bytes.Buffer
	writer, err := ogg.NewWriterWithConfig(&encoded, ogg.WriterConfig{
		SampleRate: uint32(wav.SampleRate), Channels: 1, PreSkip: uint16(preSkip),
	})
	if err != nil {
		return nil, err
	}
	frame := make([]int16, wav.SampleRate/50)
	var packet [4096]byte
	samples := len(wav.PCM) / 2
	lastSample := samples + lookahead
	for offset := 0; offset < lastSample; offset += len(frame) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for i := range frame {
			frame[i] = 0
			if offset+i < samples {
				frame[i] = int16(binary.LittleEndian.Uint16(wav.PCM[(offset+i)*2:]))
			}
		}
		size, err := encoder.EncodeInt16(frame, packet[:])
		if err != nil {
			return nil, err
		}
		if offset+len(frame) >= lastSample {
			// Put the exact playback end on the final audio page. The final
			// Opus packet can contain padding beyond that granule position.
			last := ogg.Page{HeaderType: ogg.PageFlagEOS, GranulePos: uint64(lastSample) * uint64(granuleScale),
				SerialNumber: writer.Serial(), PageSequence: writer.PageCount(), Segments: ogg.BuildSegmentTable(size), Payload: packet[:size]}
			encoded.Write(last.Encode())
			return encoded.Bytes(), nil
		}
		if err := writer.WritePacket(packet[:size], len(frame)*granuleScale); err != nil {
			return nil, err
		}
	}
	return nil, fmt.Errorf("could not encode Telegram voice")
}
