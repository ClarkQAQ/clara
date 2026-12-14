package gobash_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/png"
	"strings"
	"testing"

	gobash "clara/pkg/go-bash"
	"clara/pkg/go-bash/command"
)

func mediaOutput(t *testing.T, b *gobash.Bash, script string) string {
	t.Helper()
	res := runScript(t, b, script)
	if res.ExitCode != 0 {
		t.Fatalf("%s exited %d: %s", script, res.ExitCode, res.Stderr)
	}
	return res.Stdout
}

func TestMediaAudioPipeline(t *testing.T) {
	// Both sides of the binary pipe need independent instances of the same module.
	b := newBash(t)
	mediaOutput(t, b, `set -o pipefail
		ffmpeg -v error -f lavfi -i sine=duration=0.25 -c:a libmp3lame -f mp3 pipe:1 |
		ffmpeg -v error -i pipe:0 -c:a pcm_s16le -ac 1 -ar 16000 tone.wav`)
	if got := mediaOutput(t, b, `ffprobe -v error -show_entries stream=codec_name,sample_rate,channels -of csv=p=0 tone.wav`); got != "pcm_s16le,16000,1\n" {
		t.Fatalf("WAV stream: %q", got)
	}
	got := mediaOutput(t, b, `ffmpeg -v error -i tone.wav -c:a libopus -f ogg - > tone.ogg &&
		ffprobe -v error -show_entries stream=codec_name -of csv=p=0 - < tone.ogg`)
	if got != "opus\n" {
		t.Fatalf("Opus stream: %q", got)
	}
}

func TestMediaCommands(t *testing.T) {
	b := newBash(t)
	if got := mediaOutput(t, b, "which ffmpeg ffprobe"); got != "/bin/ffmpeg\n/bin/ffprobe\n" {
		t.Fatalf("which: %q", got)
	}
	filtered := runCapture(t, gobash.BashOptions{Commands: []command.Name{"which", "ffprobe"}}, "which ffmpeg ffprobe")
	if filtered.ExitCode != 1 || filtered.Stdout != "/bin/ffprobe\n" {
		t.Fatalf("filtered which: %+v", filtered)
	}
	for _, name := range []string{"ffmpeg", "ffprobe"} {
		if got := mediaOutput(t, b, "/bin/"+name+" -version"); !strings.HasPrefix(got, name+" version n5.1.10") {
			t.Fatalf("unexpected version: %q", got)
		}
		res := runScript(t, b, name+" -v error -i missing.mp4")
		if res.ExitCode != 1 || !strings.Contains(res.Stderr, "missing.mp4") {
			t.Errorf("%s missing input: %+v", name, res)
		}
	}
}

func TestMediaVideo(t *testing.T) {
	b := newBash(t)
	got := mediaOutput(t, b, `mkdir frames && cd frames &&
		ffmpeg -v error -f lavfi -i testsrc2=size=64x48:rate=5:duration=0.6 -f lavfi -i sine=duration=0.6 -c:v libx264 -g 1 -c:a aac '../测试 视频.mp4' &&
		ffmpeg -v error -i '../测试 视频.mp4' -vf scale=32:24 -frames:v 2 '照片 %02d.png' &&
		ffmpeg -v error -ss 0.2 -i '../测试 视频.mp4' -t 0.2 -c copy /tmp/clip.mp4 &&
		ffprobe -v error -show_entries stream=codec_name,duration -of json /tmp/clip.mp4`)
	var probe struct {
		Streams []struct {
			Codec    string  `json:"codec_name"`
			Duration float64 `json:"duration,string"`
		}
	}
	if err := json.Unmarshal([]byte(got), &probe); err != nil || len(probe.Streams) != 2 ||
		probe.Streams[0].Codec != "h264" || probe.Streams[0].Duration != 0.2 || probe.Streams[1].Codec != "aac" {
		t.Fatalf("trimmed streams: %s (%v)", got, err)
	}
	for _, name := range []string{"照片 01.png", "照片 02.png"} {
		data, err := b.FS().ReadFile("/home/user/frames/" + name)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil || img.Width != 32 || img.Height != 24 {
			t.Errorf("%s: %+v (%v)", name, img, err)
		}
	}
}

func TestMediaOverwrite(t *testing.T) {
	b := newBash(t)
	mediaOutput(t, b, "printf original > out.wav")
	const convert = " -f lavfi -i sine=duration=0.1 out.wav"
	if res := runScript(t, b, "ffmpeg -v error -n"+convert); res.ExitCode != 1 || mediaOutput(t, b, "cat out.wav") != "original" {
		t.Fatalf("ffmpeg -n: %+v", res)
	}
	mediaOutput(t, b, "ffmpeg -v error -y"+convert)
	if got := mediaOutput(t, b, "head -c 4 out.wav"); got != "RIFF" {
		t.Fatalf("overwritten WAV header: %q", got)
	}
}

type cancelMediaOnWrite func()

func (cancel cancelMediaOnWrite) Write(p []byte) (int, error) {
	cancel()
	return len(p), nil
}

func TestMediaCancellation(t *testing.T) {
	b := newBash(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	res, err := b.Exec(ctx, "ffmpeg -v error -f lavfi -i sine=duration=30 -f s16le -", gobash.ExecOptions{Stdout: cancelMediaOnWrite(cancel)})
	if ctx.Err() == nil || !errors.Is(err, context.Canceled) && (err != nil || res.ExitCode == 0) {
		t.Fatalf("cancellation: %+v, %v", res, err)
	}
	res = runScript(t, b, "timeout 0.05 ffmpeg -v error -f lavfi -i testsrc=size=640x480:duration=20 -f null -")
	if res.ExitCode != 124 {
		t.Fatalf("timeout: %+v", res)
	}
	mediaOutput(t, b, "ffprobe -version")
}
