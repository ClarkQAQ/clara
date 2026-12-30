package appwire

import (
	"io/fs"
	"time"

	corefs "clara/pkg/tool/fs"
	"clara/pkg/util/errs"
)

const (
	DesktopVersion   = 2
	DesktopChunkSize = 1 << 20
)

// DesktopHello is sent once by a connector after the authenticated upgrade.
type DesktopHello struct {
	// FileTransfers enables list.stream, mkdir.single, realpath and rename.exclusive.
	FileTransfers bool `json:"file_transfers,omitempty"`
	// VerifiedRemoval enables remove.verified for cross-endpoint move sources.
	VerifiedRemoval bool   `json:"verified_removal,omitempty"`
	Terminals       bool   `json:"terminals,omitempty"`
	OutputChunks    bool   `json:"output_chunks,omitempty"`
	CommandChunks   bool   `json:"command_chunks,omitempty"`
	Home            string `json:"home"`
	Shell           string `json:"shell"`
}

// DesktopRequest uses a connection-local ID. An upload, terminal or command may span several frames
// with the same ID. State notifications use ID zero and have no reply.
type DesktopRequest struct {
	OutputChunks bool              `json:"output_chunks,omitempty"`
	ID           uint64            `json:"id"`
	Method       string            `json:"method"`
	Enabled      bool              `json:"enabled,omitempty"`
	Path         corefs.Path       `json:"path,omitempty"`
	To           corefs.Path       `json:"to,omitempty"`
	Offset       int64             `json:"offset,omitempty"`
	Limit        int64             `json:"limit,omitempty"`
	Data         []byte            `json:"data,omitempty"`
	More         bool              `json:"more,omitempty"`
	Mode         fs.FileMode       `json:"mode,omitempty"`
	CreateDirs   bool              `json:"create_dirs,omitempty"`
	Overwrite    bool              `json:"overwrite,omitempty"`
	Recursive    bool              `json:"recursive,omitempty"`
	Expected     *corefs.Removal   `json:"expected,omitempty"`
	Command      string            `json:"command,omitempty"`
	Env          map[string]string `json:"env,omitempty"`
	Timeout      time.Duration     `json:"timeout,omitempty"`
	MaxOutput    int               `json:"max_output,omitempty"`
}

// Each negotiated command frame starts at Offset and has More set.
// The final status frame carries the total byte count in Offset.
// Directory listings use the same sequence with entry counts instead of bytes.
type DesktopResponse struct {
	StreamError    string         `json:"-"` // Only observed by the receiving host.
	More           bool           `json:"more,omitempty"`
	Offset         int64          `json:"offset,omitempty"`
	ID             uint64         `json:"id"`
	Code           errs.Code      `json:"code,omitempty"`
	Error          string         `json:"error,omitempty"`
	OutcomeUnknown bool           `json:"outcome_unknown,omitempty"`
	Entry          *corefs.Entry  `json:"entry,omitempty"`
	Entries        []corefs.Entry `json:"entries,omitempty"`
	Data           []byte         `json:"data,omitempty"`
	Output         string         `json:"output,omitempty"`
	ExitCode       int            `json:"exit_code,omitempty"`
	TimedOut       bool           `json:"timed_out,omitempty"`
	ShellExitAfter time.Duration  `json:"shell_exit_after,omitempty"`
}
