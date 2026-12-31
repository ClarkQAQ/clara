package telegram

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"testing"
	"time"

	"clara/internal/selected/channels/cloud/wire"
	"clara/internal/selected/settings/cloud"
	"clara/pkg/tool/audio"
	"github.com/tcolgate/mp3"
	"github.com/thesyncim/gopus/container/ogg"
)

func TestPrepareTelegramPhotoAndSticker(t *testing.T) {
	ctx := t.Context()
	picture := image.NewNRGBA(image.Rect(0, 0, 32, 16))
	picture.SetNRGBA(0, 0, color.NRGBA{R: 200, G: 180, A: 100})
	var source bytes.Buffer
	if err := png.Encode(&source, picture); err != nil {
		t.Fatal(err)
	}
	file := wire.File{Name: "image.bin", Mime: "application/octet-stream", Body: source.Bytes()}

	file.Type = wire.AttachmentFile
	document, err := prepareTestMedia(ctx, file)
	if err != nil || document.Name != file.Name || document.Mime != file.Mime || !bytes.Equal(document.Body, file.Body) {
		t.Fatalf("document preparation changed original bytes or metadata: %v", err)
	}
	file.Type = wire.AttachmentImage
	photo, err := prepareTestMedia(ctx, file)
	if err != nil || photo.Name != "image.png" || photo.Mime != "image/png" || !bytes.Equal(photo.Body, file.Body) ||
		photo.Media.Width != 32 || photo.Media.Height != 16 {
		t.Fatalf("bad photo: %s %s %+v, %v", photo.Name, photo.Mime, photo.Media, err)
	}
	file.Type = wire.AttachmentSticker
	sticker, err := prepareTestMedia(ctx, file)
	if err != nil || sticker.Name != "image.webp" || sticker.Mime != "image/webp" ||
		sticker.Media.Width != 512 || sticker.Media.Height != 256 || bytes.Equal(sticker.Body, file.Body) {
		t.Fatalf("bad sticker: %s %s %+v, %v", sticker.Name, sticker.Mime, sticker.Media, err)
	}
	decoded, format, err := image.Decode(bytes.NewReader(sticker.Body))
	if err != nil || format != "webp" || decoded.Bounds().Dx() != 512 || decoded.Bounds().Dy() != 256 {
		t.Fatalf("bad encoded WebP: %s, %v", format, err)
	}
	_, _, _, cornerAlpha := decoded.At(0, 0).RGBA()
	if cornerAlpha == 0 || cornerAlpha == 65535 {
		t.Fatalf("sticker lost partial alpha: %d", cornerAlpha)
	}

	sticker.Type = wire.AttachmentImage
	photo, err = prepareTestMedia(ctx, sticker)
	if err != nil || photo.Mime != "image/png" || photo.Name != "image.png" || photo.Media.Width != 512 || photo.Media.Height != 256 {
		t.Fatalf("could not use WebP as a photo: %s %+v, %v", photo.Name, photo.Media, err)
	}
	if _, format, err := image.Decode(bytes.NewReader(photo.Body)); err != nil || format != "png" {
		t.Fatalf("bad converted PNG: %s, %v", format, err)
	}
}

func TestPrepareTelegramVoiceClipsAtExactSample(t *testing.T) {
	const sampleRate = 24000
	const samples = 1199
	var pcm [samples * 2]byte
	for i := range samples {
		wave := int16(8000 * math.Sin(float64(i)*2*math.Pi*440/sampleRate))
		binary.LittleEndian.PutUint16(pcm[i*2:], uint16(wave))
	}
	wav, err := audio.EncodeWAV(pcm[:], sampleRate)
	if err != nil {
		t.Fatal(err)
	}
	voice, err := prepareTestMedia(t.Context(), wire.File{Name: "line.wav", Body: wav, Type: wire.AttachmentVoice})
	want := time.Duration(samples) * time.Second / sampleRate
	if err != nil || voice.Name != "line.ogg" || voice.Mime != "audio/ogg" || voice.Media.Duration != want {
		t.Fatalf("bad voice: %s %s %+v, %v", voice.Name, voice.Mime, voice.Media, err)
	}
	reader, err := ogg.NewReader(bytes.NewReader(voice.Body))
	if err != nil || reader.Channels() != 1 || reader.PreSkip() != 312 {
		t.Fatalf("bad Ogg Opus headers: %v", err)
	}
	var final *ogg.Page
	for rest := voice.Body; len(rest) > 0; {
		page, size, err := ogg.ParsePage(rest)
		if err != nil {
			t.Fatal(err)
		}
		final, rest = page, rest[size:]
	}
	if final == nil || !final.IsEOS() || len(final.Payload) == 0 || final.GranulePos-uint64(reader.PreSkip()) != samples*2 {
		t.Fatalf("bad Opus tail: %+v", final)
	}
	reused, err := prepareTestMedia(t.Context(), voice)
	if err != nil || reused.Media.Duration != want || !bytes.Equal(reused.Body, voice.Body) {
		t.Fatalf("valid original Opus could not pass through: %+v, %v", reused.Media, err)
	}
	corrupt := bytes.Clone(voice.Body)
	corrupt[len(corrupt)-1] ^= 1
	voice.Body = corrupt
	if _, err := prepareTestMedia(t.Context(), voice); !errors.Is(err, wire.ErrAttachmentUnavailable) {
		t.Fatalf("corrupt Ogg packet error = %v", err)
	}
}

func TestTelegramVoiceResamplesSpeechRates(t *testing.T) {
	for _, rate := range []int{22050, 32000, 44100} {
		pcm := make([]byte, (rate/10+1)*2)
		wav, err := audio.EncodeWAV(pcm, rate)
		if err != nil {
			t.Fatal(err)
		}
		file, err := prepareVoice(t.Context(), wire.File{Body: wav, Name: "voice.wav"})
		if err != nil {
			t.Fatal(err)
		}
		duration, err := oggVoiceDuration(t.Context(), file.Body)
		if err != nil || math.Abs(float64(duration-file.Media.Duration)) > float64(time.Second)/opusGranuleRate {
			t.Fatalf("rate %d: duration %v, want %v: %v", rate, duration, file.Media.Duration, err)
		}
	}
}

func TestPrepareTelegramMusicAndVideo(t *testing.T) {
	const frames = 20
	music := bytes.Repeat(mp3.SilentBytes, frames)
	for _, test := range []struct {
		name, fixture, output, mime string
		kind                        wire.AttachmentType
		duration                    time.Duration
		width, height               int
		silent, streamable          bool
	}{
		{name: "MP3", output: "test.mp3", mime: "audio/mpeg", kind: wire.AttachmentAudio, duration: frames * mp3.SilentFrame.Duration()},
		{name: "AAC M4A", fixture: "silence-aac.m4a", output: "test.m4a", mime: "audio/mp4", kind: wire.AttachmentAudio, duration: 300 * time.Millisecond},
		{name: "H.264 MP4", fixture: "solid-h264.mp4", output: "test.mp4", mime: "video/mp4", kind: wire.AttachmentVideo, duration: 300 * time.Millisecond,
			width: 64, height: 48, silent: true, streamable: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := music
			if test.fixture != "" {
				var err error
				body, err = os.ReadFile("testdata/" + test.fixture)
				if err != nil {
					t.Fatal(err)
				}
			}
			ready, err := prepareTestMedia(t.Context(), wire.File{Name: "test.bin", Body: body, Type: test.kind})
			if err != nil || ready.Name != test.output || ready.Mime != test.mime || ready.Media == nil || !bytes.Equal(ready.Body, body) {
				t.Fatalf("bad prepared media: %s %s %+v, %v", ready.Name, ready.Mime, ready.Media, err)
			}
			want := wire.FileMedia{Duration: test.duration, Width: test.width, Height: test.height, Silent: test.silent, Streamable: test.streamable}
			if *ready.Media != want {
				t.Fatalf("media = %+v, want %+v", *ready.Media, want)
			}
		})
	}
}

func TestPrepareTelegramRejectsInvalidMedia(t *testing.T) {
	for _, kind := range []wire.AttachmentType{wire.AttachmentImage, wire.AttachmentSticker, wire.AttachmentVoice, wire.AttachmentAudio, wire.AttachmentVideo} {
		t.Run(string(kind), func(t *testing.T) {
			_, err := prepareTestMedia(t.Context(), wire.File{Name: "declared.mp4", Mime: "video/mp4", Body: []byte("invalid video"), Type: kind})
			if !errors.Is(err, wire.ErrAttachmentUnavailable) {
				t.Fatalf("bad media error = %v", err)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := prepareTestMedia(ctx, wire.File{Type: wire.AttachmentVoice}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation error = %v", err)
	}
}

func prepareTestMedia(ctx context.Context, file wire.File) (wire.File, error) {
	return prepareMedia(ctx, file, runtimesettings.DefaultLimits().ImagePixels)
}
