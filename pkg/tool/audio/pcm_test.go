package audio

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

func TestPCM16WAVPadsTrailingByte(t *testing.T) {
	const rate = 24000
	input := []byte{42, 2, 3}
	if _, err := EncodeWAV(input, rate); err == nil {
		t.Fatal("strict mono encoder accepted a partial sample")
	}
	data, err := PCM16WAV(input, rate, 2)
	if err != nil {
		t.Fatal(err)
	}
	got, err := InspectWAV(data)
	if err != nil || got.Channels != 2 || got.SampleRate != rate || !bytes.Equal(got.PCM, []byte{42, 2, 3, 0}) {
		t.Fatalf("stereo WAV = %+v, %v", got, err)
	}
}
