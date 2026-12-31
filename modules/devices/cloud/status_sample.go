package device

import (
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"

	"clara/pkg/tool/shell"
)

//go:embed status.sh
var posixStatus string

//go:embed status.ps1
var windowsStatus string

func statusCommand(platform string) string {
	if platform == "windows" {
		// PowerShell accepts UTF-16LE here, including through a cmd.exe login.
		script := utf16.Encode([]rune(windowsStatus))
		data := make([]byte, 2*len(script))
		for i, c := range script {
			binary.LittleEndian.PutUint16(data[2*i:], c)
		}
		return "powershell.exe -NoProfile -NonInteractive -EncodedCommand " + base64.StdEncoding.EncodeToString(data)
	}
	var command strings.Builder
	command.WriteString("sh -c ")
	shell.WriteQuotedWord(&command, posixStatus)
	return command.String()
}

type StatusSpec struct {
	OS, Arch, Hostname, Volume string
	CPUs                       uint32
	MemoryBytes, DiskBytes     uint64
}

type StatusUsage struct {
	CPUPercent, MemoryPercent, DiskPercent, Load1 *float64
}

func parseStatus(output string) (StatusSpec, StatusUsage) {
	fields := make(map[string]string)
	for line := range strings.SplitSeq(output, "\n") {
		if value, ok := strings.CutPrefix(line, "clara.status."); ok {
			if key, v, ok := strings.Cut(value, "="); ok {
				fields[key] = strings.TrimSpace(v)
			}
		}
	}
	count, err := strconv.ParseUint(fields["cpus"], 10, 32)
	if err != nil {
		count = 0
	}
	bytes := func(key string) uint64 {
		value, err := strconv.ParseUint(fields[key], 10, 64)
		if err != nil {
			return 0
		}
		return value
	}
	spec := StatusSpec{OS: fields["os"], Arch: strings.ToLower(fields["arch"]), Hostname: fields["hostname"],
		Volume: fields["volume"], CPUs: uint32(count), MemoryBytes: bytes("memory_bytes"), DiskBytes: bytes("disk_bytes")}
	reading := func(key string) *float64 {
		n, err := strconv.ParseFloat(fields[key], 64)
		if err != nil || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
			return nil
		}
		return &n
	}
	usage := StatusUsage{CPUPercent: reading("cpu_percent"), Load1: reading("load_1")}
	if usage.CPUPercent != nil && *usage.CPUPercent > 100 {
		usage.CPUPercent = nil
	}
	if available, err := strconv.ParseUint(fields["memory_available"], 10, 64); err == nil && spec.MemoryBytes > 0 && available <= spec.MemoryBytes {
		usage.MemoryPercent = new(100 * float64(spec.MemoryBytes-available) / float64(spec.MemoryBytes))
	}
	if used, err := strconv.ParseUint(fields["disk_used"], 10, 64); err == nil && spec.DiskBytes > 0 && used <= spec.DiskBytes {
		usage.DiskPercent = new(100 * float64(used) / float64(spec.DiskBytes))
	}
	return spec, usage
}
