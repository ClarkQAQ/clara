package asr

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/thesyncim/gopus/container/ogg"

	wave "clara/pkg/tool/audio"
)

func wavFixture(t *testing.T, rate, channels, frames int) []byte {
	t.Helper()
	data, err := wave.EncodeWAV(make([]byte, 2*channels*frames), rate)
	if err != nil {
		t.Fatal(err)
	}
	binary.LittleEndian.PutUint16(data[22:], uint16(channels))
	binary.LittleEndian.PutUint32(data[28:], uint32(rate*2*channels))
	binary.LittleEndian.PutUint16(data[32:], uint16(channels*2))
	return data
}

func opusFixture(t *testing.T, channels uint8, samples int) []byte {
	t.Helper()
	var data bytes.Buffer
	writer, err := ogg.NewWriter(&data, 48000, channels)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.WritePacket([]byte{0xf8, 0xff, 0xfe}, samples); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestASRChecksAudioBeforeUpload(t *testing.T) {
	for _, rate := range []int{8000, 16000, 22050, 24000, 32000, 44100, 48000} {
		if _, err := Parse(wavFixture(t, rate, 2, rate), 8<<20, 120); err != nil {
			t.Fatalf("stereo %d Hz: %v", rate, err)
		}
	}
	for _, test := range []struct {
		name string
		data []byte
		want error
	}{
		{"empty", nil, ErrInvalid},
		{"no samples", wavFixture(t, 16000, 1, 0), ErrInvalid},
		{"unsupported rate", wavFixture(t, 12000, 1, 10), ErrInvalid},
		{"unsupported channels", wavFixture(t, 8000, 3, 10), ErrInvalid},
		{"max duration", wavFixture(t, 16000, 2, 120*16000), nil},
		{"long WAV", wavFixture(t, 8000, 1, 120*8000+1), ErrTooLong},
		{"oversize", make([]byte, 8<<20+1), ErrTooLarge},
		{"MP3", []byte("ID3"), ErrInvalid},
		{"bad Ogg", []byte("OggS"), ErrInvalid},
		{"max Ogg", opusFixture(t, 1, 120*48000+ogg.DefaultPreSkip), nil},
		{"long Ogg", opusFixture(t, 1, 120*48000+ogg.DefaultPreSkip+1), ErrTooLong},
	} {
		if _, err := Parse(test.data, 8<<20, 120); !errors.Is(err, test.want) {
			t.Errorf("%s: %v, want %v", test.name, err, test.want)
		}
	}
}

func TestDeepSeekASRUpload(t *testing.T) {
	for name, data := range map[string][]byte{
		"speech.wav": wavFixture(t, 16000, 1, 16000),
		"speech.ogg": opusFixture(t, 2, 960),
	} {
		t.Run(name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1/tools/asr" || r.Header.Get("Authorization") != "Bearer key" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
				}
				file, header, err := r.FormFile("file")
				if err != nil {
					t.Error(err)
					return
				}
				defer file.Close()
				if header.Filename != name || len(r.MultipartForm.Value) != 0 || len(r.MultipartForm.File) != 1 {
					t.Errorf("unexpected form: %+v", r.MultipartForm)
				}
				if body, err := io.ReadAll(file); err != nil || !bytes.Equal(body, data) {
					t.Errorf("unexpected audio (%d bytes): %v", len(body), err)
				}
				io.WriteString(w, `{"request_id":"request","text":"你好","duration_ms":3200}`)
			}))
			defer upstream.Close()
			provider, err := New(t.Context(), Config{Provider: "deepseek", Endpoint: upstream.URL + "/v1/", Secret: " key "})
			if err != nil {
				t.Fatal(err)
			}
			audio, err := Parse(data, 32<<20, 600)
			if err != nil {
				t.Fatal(err)
			}
			result, err := provider.Recognize(t.Context(), audio)
			if err != nil || result.Text != "你好" || result.DurationMS != 3200 {
				t.Fatalf("recognize = %+v, %v", result, err)
			}
		})
	}
}

func TestDeepSeekASRErrors(t *testing.T) {
	audio, err := Parse(wavFixture(t, 16000, 1, 32), 8<<20, 120)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		code int
		body string
		want error
	}{
		{400, "bad format", ErrInvalid},
		{408, "", ErrTimeout},
		{413, "", ErrTooLarge},
		{429, "", ErrBusy},
		{503, "", ErrBusy},
		{504, "", ErrTimeout},
		{401, "secret", ErrUnavailable},
		{200, `{"error":{"message":"secret"}}`, ErrUnavailable},
		{200, `{"request_id":"1","text":null,"duration_ms":1}`, ErrUnavailable},
		{200, `{"request_id":"1","text":"ok","duration_ms":120001}`, ErrUnavailable},
		{200, `{"request_id":"1","text":"ok"}`, ErrUnavailable},
		{200, "truncated", ErrUnavailable},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(test.code)
			io.WriteString(w, test.body)
		}))
		provider, err := New(t.Context(), Config{Provider: "deepseek", Endpoint: server.URL, Secret: "secret"})
		if err != nil {
			t.Fatal(err)
		}
		result, err := provider.Recognize(t.Context(), audio)
		server.Close()
		if !errors.Is(err, test.want) || result != (Result{}) {
			t.Errorf("HTTP %d %s: %+v, %v", test.code, test.body, result, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	provider, err := New(t.Context(), Config{Provider: "deepseek", Endpoint: "https://example.invalid", Secret: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Recognize(ctx, audio); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled before upload: %v", err)
	}
}

func TestSegmentsRespectProviderAndSiteLimits(t *testing.T) {
	const rate = 8000
	data := wavFixture(t, rate, 2, rate*121)
	for i := range rate * 121 {
		binary.LittleEndian.PutUint16(data[wave.WAVHeaderBytes+i*4:], uint16(i))
	}
	for _, tc := range []struct {
		maxBytes, maxSeconds, want int
	}{
		{32 << 20, 600, 120},
		{32 << 20, 60, 60},
		{wave.WAVHeaderBytes + rate*2*30, 600, 30},
	} {
		samples, parts := 0, 0
		err := Segments(t.Context(), "deepseek", data, tc.maxBytes, tc.maxSeconds, func(audio Audio, offset int64) error {
			if offset != int64(samples)*1000/rate || len(audio.data) > tc.maxBytes {
				t.Fatalf("segment %d at %d ms, size %d", parts, offset, len(audio.data))
			}
			wav, err := wave.DecodeWAV(audio.data)
			if err != nil || wav.SampleRate != rate || len(wav.PCM) != min(tc.want*rate, rate*121-samples)*2 {
				t.Fatalf("segment %d: %d bytes, err %v", parts, len(wav.PCM), err)
			}
			for i := 0; i < len(wav.PCM); i += 2 {
				if binary.LittleEndian.Uint16(wav.PCM[i:]) != uint16(samples) {
					t.Fatal("left channel samples missing or out of order")
				}
				samples++
			}
			parts++
			return nil
		})
		if err != nil || parts != 120/tc.want+1 || samples != rate*121 {
			t.Fatalf("parts %d, samples %d, err %v", parts, samples, err)
		}
	}
}

func TestSegmentsPreserveOpusPreSkipAndCancellation(t *testing.T) {
	var buf bytes.Buffer
	writer, err := ogg.NewWriter(&buf, 48000, 1)
	if err != nil {
		t.Fatal(err)
	}
	for range 55 {
		if err := writer.WritePacket([]byte{0xf8, 0xff, 0xfe}, 960); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	samples := 0
	err = Segments(t.Context(), "deepseek", buf.Bytes(), 1<<20, 1, func(audio Audio, offset int64) error {
		if offset != int64(samples)*1000/48000 {
			t.Fatalf("unexpected offset %d", offset)
		}
		pcm, err := wave.DecodeWAV(audio.data)
		if err != nil {
			return err
		}
		samples += len(pcm.PCM) / 2
		return nil
	})
	if err != nil || samples != 55*960-ogg.DefaultPreSkip {
		t.Fatalf("samples %d, err %v", samples, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	err = Segments(ctx, "deepseek", buf.Bytes(), 1<<20, 1, func(Audio, int64) error { calls++; cancel(); return nil })
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("calls %d, error %v", calls, err)
	}
}

func TestASRProviderHonorsChannelTimeout(t *testing.T) {
	audio, err := Parse(wavFixture(t, 16000, 1, 32), 8<<20, 120)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"request_id":"1","text":"ok","duration_ms":1}`)
	}))
	defer server.Close()
	for _, provider := range []string{"deepseek", "audiocpp"} {
		ch := Config{Provider: provider, Endpoint: server.URL, Secret: "test"}
		ch.Timeout = time.Nanosecond
		client, err := New(t.Context(), ch)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.Recognize(t.Context(), audio); !errors.Is(err, ErrTimeout) {
			t.Errorf("%s did not use the ASR timeout: %v", provider, err)
		}
	}
}
