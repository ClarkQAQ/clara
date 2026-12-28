package agentfs

import (
	"bytes"
	"strings"
	"testing"

	"clara/internal/asr"
	"clara/internal/runtimesettings"
	"clara/internal/speech"
)

func TestBashMediaCommandSelection(t *testing.T) {
	store, _ := workspaceStore(t)
	cwd := func() string { return DefaultCwd }
	disabled := BashTool(Namespace{Store: store, Account: "one"}, nil, cwd, CommandOptions{Remote: true})
	description := disabled.Info().Description
	if strings.Contains(description, "ffmpeg") || strings.Contains(description, "ffprobe") || strings.Contains(description, "ssh://") || !strings.Contains(description, "device://") {
		t.Fatalf("unexpected command description: %s", description)
	}
	for _, script := range []string{"ffmpeg -version", "ffprobe -version", "/bin/ffmpeg -version", "/usr/bin/ffprobe -version", "(ffmpeg -version)", "bash -c 'ffprobe -version'"} {
		result := invoke(t, disabled, map[string]string{"command": script})
		if !result.IsError || !strings.HasPrefix(result.Content, "Exit 127\n") || !strings.Contains(result.Content, "command not found") {
			t.Errorf("%s: %+v", script, result)
		}
	}
	if result := invoke(t, disabled, map[string]string{"command": "which ffmpeg ffprobe"}); !result.IsError || result.Content != "Exit 1\n" {
		t.Errorf("disabled commands: %+v", result)
	}
	if result := invoke(t, disabled, map[string]string{"command": "which cat mv ln"}); result.IsError || result.Content != "Exit 0\n/bin/cat\n/bin/mv\n/bin/ln\n" {
		t.Errorf("other commands: %+v", result)
	}
	enabled := BashTool(Namespace{Store: store, Account: "one"}, nil, cwd, CommandOptions{Remote: true, FFmpegEnabled: true})
	if enabled.Info().Description != description {
		t.Error("media availability changed the bash tool definition")
	}
	if result := invoke(t, enabled, map[string]string{"command": "which ffmpeg ffprobe"}); result.IsError || result.Content != "Exit 0\n/bin/ffmpeg\n/bin/ffprobe\n" {
		t.Errorf("default commands: %+v", result)
	}
}

func TestBashMediaFastStart(t *testing.T) {
	store, _ := workspaceStore(t)
	shell := BashTool(Namespace{Store: store, Account: "one"}, nil, func() string { return DefaultCwd }, CommandOptions{FFmpegEnabled: true})
	result := invoke(t, shell, map[string]string{"command": `ffmpeg -v error -f lavfi -i testsrc2=duration=0.4:size=64x64 -c:v libx264 -movflags +faststart clip.mp4 &&
		ffprobe -v error -count_frames -show_entries stream=nb_read_frames -of csv=p=0 clip.mp4`})
	if result.IsError || result.Content != "Exit 0\n10\n" {
		t.Fatalf("read faststart MP4: %+v", result)
	}
}

func TestBashMediaWorkspace(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	const rate = 12000
	pcm := append(make([]byte, 2*rate), bytes.Repeat([]byte{0, 16}, rate)...)
	recording, err := speech.EncodeWAV(pcm, rate)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Write(ctx, "one", "/recording.wav", recording, 0600, false, false); err != nil {
		t.Fatal(err)
	}
	files := Files{
		Store: store, Account: "one", LocalRoot: "/project",
		WorkspaceOptions: WorkspaceOptions{ProjectID: "project"},
	}
	if err := store.Mkdir(ctx, files.Account, files.LocalRoot, 0755, false); err != nil {
		t.Fatal(err)
	}
	cwd := func() string { return WorkspaceCwd("", files.LocalRoot) }
	shell := BashTool(files.namespace(), nil, cwd, CommandOptions{FFmpegEnabled: true})
	result := invoke(t, shell, map[string]string{"command": `ffmpeg -v error -ss 1 -i /mnt/recording.wav -t 0.5 -vn -ac 1 -ar 16000 -c:a pcm_s16le /tmp/part.wav &&
		ffmpeg -v error -i /tmp/part.wav -c:a copy clip.wav`})
	if result.IsError || result.Content != "Exit 0\n" {
		t.Fatalf("extract audio: %+v", result)
	}
	result = invoke(t, shell, map[string]string{"command": `test ! -e /tmp/part.wav &&
		ffprobe -v error -show_entries stream=sample_rate -of csv=p=0 clip.wav`})
	if result.IsError || result.Content != "Exit 0\n16000\n" {
		t.Fatalf("probe saved clip: %+v", result)
	}
	source, err := files.ReadFileSource(ctx, "/mnt/project/clip.wav", 0)
	if err != nil {
		t.Fatal(err)
	}
	limits := runtimesettings.ToolLimits{}.Effective()
	if _, err := asr.Parse(source.Data, limits.ASRBytes, limits.ASRSeconds); err != nil {
		t.Fatalf("ASR rejected clip: %v", err)
	}
	clip, err := speech.DecodeWAV(source.Data)
	if err != nil || clip.SampleRate != 16000 || len(clip.PCM) != 16000 {
		t.Fatalf("expected half a second of mono PCM, got %d bytes at %d Hz: %v", len(clip.PCM), clip.SampleRate, err)
	}
	if len(bytes.Trim(clip.PCM, "\x00")) == 0 {
		t.Fatal("seek returned the silent first second")
	}

	result = invoke(t, shell, map[string]string{"command": `ffmpeg -v error -y -i clip.wav /mnt/recording.wav`})
	if !result.IsError || !strings.HasPrefix(result.Content, "Exit 1\n") {
		t.Fatalf("expected read-only mount to reject overwrite: %+v", result)
	}
	if data, err := store.Read(ctx, "one", "/recording.wav"); err != nil || !bytes.Equal(data, recording) {
		t.Fatalf("read-only input changed: %v", err)
	}
	other := BashTool(Namespace{Store: store, Account: "two"}, nil, func() string { return DefaultCwd }, CommandOptions{FFmpegEnabled: true})
	result = invoke(t, other, map[string]string{"command": `ffprobe -v error /mnt/project/clip.wav`})
	if !result.IsError || !strings.HasPrefix(result.Content, "Exit 1\n") {
		t.Fatalf("expected clip to be unavailable to another account: %+v", result)
	}
}
