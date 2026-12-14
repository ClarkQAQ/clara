package media

import (
	"slices"
	"strings"

	"clara/pkg/go-bash/fs"
)

// The WASI guest starts in /. Resolve only file operands, leaving values like
// filter graphs, stream selectors and codec options to FFmpeg.
func resolvePaths(program, cwd string, args []string) []string {
	args = slices.Clone(args)
	var format string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" && i+1 < len(args) {
			i++
			arg = args[i]
		} else if strings.HasPrefix(arg, "-") && arg != "-" {
			option, _, _ := strings.Cut(arg[1:], ":")
			if flagOnly(option) || i+1 == len(args) {
				continue
			}
			i++
			switch option {
			case "f":
				format = args[i]
			case "i":
				if format != "lavfi" {
					args[i] = resolveFile(cwd, args[i])
				}
				format = ""
			case "o", "progress", "filter_script", "filter_complex_script", "passlogfile",
				"vstats_file", "attach", "dump_attachment", "sdp_file", "fpre",
				"segment_list", "hls_segment_filename", "graph_file":
				args[i] = resolveFile(cwd, args[i])
			}
			continue
		}
		if format != "tee" && (program != "ffprobe" || format != "lavfi") {
			args[i] = resolveFile(cwd, arg)
		}
		format = ""
	}
	return args
}

func resolveFile(cwd, value string) string {
	if value == "" || value == "-" {
		return value
	}
	if file, ok := strings.CutPrefix(value, "file:"); ok {
		return "file:" + fs.Resolve(cwd, file)
	}
	if prefix, _, ok := strings.Cut(value, ":"); ok && !strings.Contains(prefix, "/") {
		// Let FFmpeg interpret protocol URLs such as pipe:1.
		return value
	}
	return fs.Resolve(cwd, value)
}

// FFmpeg 5.1 and FFprobe consume a value for AVOptions. These CLI switches
// (including negated forms such as -nostdin) do not consume the next operand.
func flagOnly(option string) bool {
	switch strings.TrimPrefix(option, "no") {
	case "hide_banner", "report", "y", "n", "ignore_unknown", "copy_unknown", "recast_media",
		"accurate_seek", "benchmark", "benchmark_all", "stdin", "dump", "hex", "re", "copyts",
		"start_at_zero", "shortest", "bitexact", "xerror", "copyinkf", "auto_conversion_filters",
		"stats", "debug_ts", "find_stream_info", "vn", "psnr", "vstats", "qphist", "force_fps",
		"an", "sn", "fix_sub_duration", "dn", "unit", "prefix", "byte_binary_prefix",
		"sexagesimal", "pretty", "show_data", "show_error", "show_format", "show_frames",
		"show_packets", "show_programs", "show_streams", "show_chapters", "count_frames",
		"count_packets", "show_program_version", "show_library_versions", "show_versions",
		"show_pixel_formats", "show_private_data", "private":
		return true
	}
	return option == "noautorotate" || option == "noautoscale"
}
