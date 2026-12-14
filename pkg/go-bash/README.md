# go-bash

Clara Cloud embeds this Go shell library as `clara/pkg/go-bash`.

- The library is based on [mark3labs/go-bash at commit a055aa7](https://github.com/mark3labs/go-bash/tree/a055aa76586428571a43bfa9786134a3511e883c), which documents the upstream implementation and threat model.
- The Clara Cloud root module builds the library and runs its Go tests with their fixtures. See the [license](LICENSE).
- Run `go test ./pkg/go-bash/...` from the repository root to verify the sandbox library on its own.

## Media commands

The default command set includes `ffmpeg` and `ffprobe`. Both use [go-ffmpreg v0.6.22](https://pkg.go.dev/codeberg.org/gruf/go-ffmpreg@v0.6.22), which embeds a single [FFmpeg](https://ffmpeg.org/) 5.1.10 WebAssembly module. [wazero](https://github.com/tetratelabs/wazero) runs it in the Go process. No CGO, system FFmpeg installation or runtime download is required.

The commands share the shell's filesystem, standard streams and execution limits. Ordinary input and output paths follow the shell's working directory. Use absolute shell paths inside filter expressions and `tee` output specifications. The build supports the `file` and `pipe` protocols and runs single-threaded without networking or hardware acceleration.

Use a seekable file for MP4 output and for WAV files that need final size headers. Run `ffmpeg -encoders` or `ffmpeg -filters` for the available features. See the [Cloud examples](../../docs/cloud/usage.md#audio-and-video-in-local-bash).

The Go package decompresses the module at startup. The first media command compiles it once per process. Each invocation gets a fresh instance. With Go 1.27.4 the stripped Linux amd64 Cloud binary grew by 7.46 MiB. In three runs of a standalone go-bash process on macOS arm64 with 18 logical CPUs, the first `ffmpeg -version` took 1.08–1.14 s after shell initialization. Peak process RSS during compilation was 566–602 MiB. Subsequent `ffmpeg -version` and `ffprobe -version` calls took under 2 ms.

The go-ffmpreg wrapper and its embedded FFmpeg build with libx264 are distributed under [GPL-3.0](builtins/media/go-ffmpreg.LICENSE). The [upstream sources](https://codeberg.org/gruf/go-ffmpreg/src/tag/v0.6.22) include the build scripts, patches and codec versions. See [FFmpeg licensing](https://ffmpeg.org/legal.html) for details.
