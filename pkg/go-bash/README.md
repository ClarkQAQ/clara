# Local Bash for Clara Cloud

Cloud runs local shell commands through `clara/pkg/go-bash`. The library is based on [mark3labs/go-bash at a055aa7](https://github.com/mark3labs/go-bash/tree/a055aa76586428571a43bfa9786134a3511e883c). See the upstream project for its implementation and threat model and the bundled [license](LICENSE) for this library.

Run the shell tests and fixtures from the Clara repository root.

```sh
go test ./pkg/go-bash/...
```

## Media commands

Use `ffprobe` to examine a recording and `ffmpeg` to transform it. Try the [Cloud examples](../../docs/cloud/usage.md#audio-and-video-in-local-bash), or inspect the available codecs and filters with `ffmpeg -encoders` and `ffmpeg -filters`.

- Both commands share shell files, standard streams and execution limits. Ordinary paths resolve against the working directory. Use absolute shell paths within filters and `tee` specifications.
- The build supports `file` and `pipe` protocols. Use a seekable output for MP4 and for WAV with final size headers.
- [go-ffmpreg v0.6.22](https://pkg.go.dev/codeberg.org/gruf/go-ffmpreg@v0.6.22) embeds [FFmpeg](https://ffmpeg.org/) 5.1.10 as a single WebAssembly module. [wazero](https://github.com/tetratelabs/wazero) runs it in-process on one thread without networking or hardware acceleration. It needs no CGO, system FFmpeg or runtime download.

### Startup cost

Go decompresses the module at startup and compiles it once on first use. Subsequent calls create fresh instances. With Go 1.27.4 the stripped Linux AMD64 Cloud binary increased by 7.46 MiB. Three standalone runs on macOS ARM64 with 18 logical CPUs gave these measurements after shell initialization.

| Measurement | Observed range |
| --- | --- |
| First `ffmpeg -version` | 1.08–1.14 s |
| Peak process RSS during compilation | 566–602 MiB |
| Later `ffmpeg -version` and `ffprobe -version` | Under 2 ms |

### Distribution

The go-ffmpreg wrapper and its embedded FFmpeg build with libx264 are distributed under [GPL-3.0](builtins/media/go-ffmpreg.LICENSE). The [upstream sources](https://codeberg.org/gruf/go-ffmpreg/src/tag/v0.6.22) include the build scripts, patches and codec versions. See [FFmpeg licensing](https://ffmpeg.org/legal.html) for details.
