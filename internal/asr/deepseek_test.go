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

	"github.com/thesyncim/gopus/container/ogg"

	"clara/internal/speech"
)

func wavFixture(t *testing.T, rate, channels, frames int) []byte {
	t.Helper()
	data, err := speech.EncodeWAV(make([]byte, 2*channels*frames), rate)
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
		if _, err := Parse(wavFixture(t, rate, 2, rate)); err != nil {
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
		{"oversize", make([]byte, MaxFileBytes+1), ErrTooLarge},
		{"MP3", []byte("ID3"), ErrInvalid},
		{"bad Ogg", []byte("OggS"), ErrInvalid},
		{"max Ogg", opusFixture(t, 1, 120*48000+ogg.DefaultPreSkip), nil},
		{"long Ogg", opusFixture(t, 1, 120*48000+ogg.DefaultPreSkip+1), ErrTooLong},
	} {
		if _, err := Parse(test.data); !errors.Is(err, test.want) {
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
			provider, err := New("deepseek", upstream.URL+"/v1/", " key ")
			if err != nil {
				t.Fatal(err)
			}
			audio, err := Parse(data)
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
	audio, err := Parse(wavFixture(t, 16000, 1, 32))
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
		provider, err := New("deepseek", server.URL, "secret")
		if err != nil {
			t.Fatal(err)
		}
		result, err := provider.Recognize(t.Context(), audio)
		server.Close()
		if err != test.want || result != (Result{}) {
			t.Errorf("HTTP %d %s: %+v, %v", test.code, test.body, result, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	provider, err := New("deepseek", "https://example.invalid", "secret")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Recognize(ctx, audio); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled before upload: %v", err)
	}
}
