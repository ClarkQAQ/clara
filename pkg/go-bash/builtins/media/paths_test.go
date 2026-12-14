package media

import (
	"strings"
	"testing"
)

func TestResolvePaths(t *testing.T) {
	for _, test := range []struct {
		program, input, want string
	}{
		{"ffmpeg", "-nostdin -y -f lavfi -i sine -i ../in.mp4 -vf scale=64:-2 -an frames/%03d.png",
			"-nostdin -y -f lavfi -i sine -i /mnt/in.mp4 -vf scale=64:-2 -an /mnt/space/frames/%03d.png"},
		{"ffmpeg", "-i file:input.wav -filter_script:a filters.txt -map 0:a -vn audio.mp3 -f ogg pipe:1",
			"-i file:/mnt/space/input.wav -filter_script:a /mnt/space/filters.txt -map 0:a -vn /mnt/space/audio.mp3 -f ogg pipe:1"},
		{"ffmpeg", "-i pipe:0 -metadata title=demo -f tee [f=wav]/tmp/a.wav|[f=wav]/tmp/b.wav",
			"-i pipe:0 -metadata title=demo -f tee [f=wav]/tmp/a.wav|[f=wav]/tmp/b.wav"},
		{"ffmpeg", "-i https://example.invalid/a.mp4 -f null -", "-i https://example.invalid/a.mp4 -f null -"},
		{"ffprobe", "-hide_banner -show_streams -show_format -of json -o streams.json -- -in.wav",
			"-hide_banner -show_streams -show_format -of json -o /mnt/space/streams.json -- /mnt/space/-in.wav"},
		{"ffprobe", "-f lavfi -show_frames testsrc", "-f lavfi -show_frames testsrc"},
	} {
		args := strings.Fields(test.input)
		got := resolvePaths(test.program, "/mnt/space", args)
		if strings.Join(got, " ") != test.want || strings.Join(args, " ") != test.input {
			t.Errorf("%s %s: got %q, want %q", test.program, test.input, got, test.want)
		}
	}
}
