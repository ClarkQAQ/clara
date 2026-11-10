package speech

import (
	"bytes"
	"testing"
)

func TestWAVRoundTrip(t *testing.T) {
	pcm := []byte{0, 0, 1, 0, 255, 127, 0, 128}
	encoded, err := EncodeWAV(pcm, 24000)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(encoded, []byte("RIFF")) || !bytes.Equal(encoded[8:12], []byte("WAVE")) {
		t.Fatalf("header = %q", encoded[:12])
	}
	decoded, err := DecodeWAV(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.SampleRate != 24000 || !bytes.Equal(decoded.PCM, pcm) {
		t.Fatalf("decoded = %+v", decoded)
	}
}

func TestDecodeWAVRejectsNonVoiceLayouts(t *testing.T) {
	encoded, err := EncodeWAV([]byte{0, 0}, 24000)
	if err != nil {
		t.Fatal(err)
	}
	encoded[22] = 2
	if _, err := DecodeWAV(encoded); err == nil {
		t.Fatal("stereo WAV was accepted as a voice")
	}
}
