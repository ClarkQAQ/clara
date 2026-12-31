package adminapi

import (
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"slices"
	"time"

	"clara/internal/apperror"
	auth "clara/internal/selected/account/cloud"
	billing "clara/internal/selected/billing/cloud"
	toolchannel "clara/internal/selected/channels/cloud/tools"
	relay "clara/internal/selected/models/cloud"
	"clara/internal/selected/observability/cloud/api"
	runtimesettings "clara/internal/selected/settings/cloud"
)

const (
	BackupFormat  = "clara-cloud-backup"
	BackupVersion = 1

	BackupAccounts = "accounts"
	BackupChannels = "model_channels"
	BackupModels   = "models"
	backupTools    = "tool_channels"
	BackupRuntime  = "runtime_settings"
	BackupCatalog  = "billing_catalog"
	backupLogs     = "log_retention"
)

var (
	BackupSections       = []string{BackupAccounts, BackupChannels, BackupModels, backupTools, BackupRuntime, BackupCatalog, backupLogs}
	ErrBackupFile        = apperror.New("backup_invalid_file", "The backup file is invalid")
	errBackupVersion     = apperror.New("backup_version_unsupported", "This backup version is not supported")
	errBackupSelection   = apperror.New("backup_invalid_selection", "Select one or more available backup sections")
	errBackupSize        = apperror.New("backup_too_large", "The backup exceeds the configured file size limit")
	errBackupUnavailable = apperror.New("backup_unavailable", "The selected backup operation is unavailable")
)

type BackupFile struct {
	Format          string                         `json:"format"`
	Version         int                            `json:"version"`
	ExportedAt      time.Time                      `json:"exported_at"`
	BillingCurrency string                         `json:"billing_currency"`
	Accounts        []auth.BackupAccount           `json:"accounts,omitzero"`
	Channels        []relay.BackupChannel          `json:"model_channels,omitzero"`
	Models          []relay.BackupModel            `json:"models,omitzero"`
	Tools           []toolchannel.Backup           `json:"tool_channels,omitzero"`
	Runtime         *backupRuntimeSettings         `json:"runtime_settings,omitzero"`
	Catalog         *billing.Settings              `json:"billing_catalog,omitzero"`
	LogRetention    *observabilityapi.LogRetention `json:"log_retention,omitzero"`
}

type backupRuntimeSettings struct {
	Overrides *runtimesettings.Limits `json:"limit_overrides,omitzero"`
	Account   runtimesettings.Account `json:"account"`
	Agent     runtimesettings.Agent   `json:"agent"`
	Storage   runtimesettings.Storage `json:"storage"`
}

func (b BackupFile) Available() []string {
	sections := make([]string, 0, len(BackupSections))
	if b.Accounts != nil {
		sections = append(sections, BackupAccounts)
	}
	if b.Channels != nil {
		sections = append(sections, BackupChannels)
	}
	if b.Models != nil {
		sections = append(sections, BackupModels)
	}
	if b.Tools != nil {
		sections = append(sections, backupTools)
	}
	if b.Runtime != nil {
		sections = append(sections, BackupRuntime)
	}
	if b.Catalog != nil {
		sections = append(sections, BackupCatalog)
	}
	if b.LogRetention != nil {
		sections = append(sections, backupLogs)
	}
	return sections
}

func orderedBackupSections(requested, available []string) ([]string, error) {
	sections := make([]string, 0, len(available))
	for _, section := range available {
		if slices.Contains(requested, section) {
			sections = append(sections, section)
		}
	}
	if len(sections) == 0 || len(sections) != len(requested) {
		return nil, errBackupSelection
	}
	return sections, nil
}

// Remove only known obsolete settings. Unknown fields still fail strict backup validation.
func backupLimits[T any](obsolete ...string) *json.Unmarshalers {
	return json.UnmarshalFunc(func(raw []byte, dest *T) error {
		var values map[string]int64
		if err := json.Unmarshal(raw, &values); err != nil {
			return err
		}
		for _, key := range obsolete {
			delete(values, key)
		}
		cleaned, err := json.Marshal(values)
		if err != nil {
			return err
		}
		return json.Unmarshal(cleaned, dest, json.RejectUnknownMembers(true), jsonv1.FormatDurationAsNano(true))
	})
}

var legacyLimits = json.WithUnmarshalers(json.JoinUnmarshalers(
	backupLimits[runtimesettings.Limits](
		"http_header_timeout", "http_body_timeout", "upstream_connect_timeout", "upstream_tls_timeout",
		"model_discovery_timeout", "codex_auth_timeout", "title_timeout", "web_timeout",
		"ocr_timeout", "asr_timeout", "speech_timeout", "speech_probe_timeout",
		"speech_handshake_timeout", "image_timeout", "mcp_timeout", "channel_delivery_timeout",
		"channel_pairing_timeout", "channel_typing_timeout", "channel_typing_clear_timeout", "wechat_upload_timeout",
		"wechat_download_timeout", "telegram_upload_per_mib", "ssh_connect_timeout", "ssh_probe_timeout",
		"desktop_hello_timeout", "desktop_write_timeout", "desktop_ping_timeout", "oidc_discovery_timeout",
		"oidc_callback_timeout", "web_account_timeout", "web_document_timeout", "web_cursor_timeout",
		"web_inbox_timeout", "web_share_timeout", "web_read_timeout", "web_discard_timeout",
		"web_greeting_timeout", "upstream_header_timeout", "upstream_idle_timeout", "task_wait",
		"command_timeout", "ssh_command_timeout", "desktop_command_timeout",
	),
	backupLimits[runtimesettings.ChannelLimits](
		"upstream_connect_timeout", "upstream_tls_timeout", "title_timeout", "model_discovery_timeout",
		"codex_auth_timeout",
	),
	backupLimits[runtimesettings.ModelLimits](
		"upstream_connect_timeout", "upstream_tls_timeout", "title_timeout",
	),
	backupLimits[runtimesettings.ToolLimits](
		"speech_probe_timeout", "speech_handshake_timeout",
	),
))

func DecodeBackupFile(data []byte) (BackupFile, error) {
	var header struct {
		Format  string `json:"format"`
		Version int    `json:"version"`
	}
	if err := json.Unmarshal(data, &header); err != nil || header.Format != BackupFormat || header.Version == 0 {
		return BackupFile{}, ErrBackupFile
	}
	if header.Version != BackupVersion {
		return BackupFile{}, errBackupVersion
	}
	var file BackupFile
	if err := json.Unmarshal(data, &file, legacyLimits, json.RejectUnknownMembers(true), jsonv1.FormatDurationAsNano(true)); err != nil || file.ExportedAt.IsZero() || len(file.Available()) == 0 {
		return BackupFile{}, ErrBackupFile
	}
	return file, nil
}

func EncodeBackupFile(file BackupFile) ([]byte, error) {
	return json.Marshal(file, jsonv1.FormatDurationAsNano(true))
}

type BackupUpload struct {
	data        []byte
	sections    []string
	overwrite   bool
	fingerprint string
}

func ReadBackupUpload(w http.ResponseWriter, r *http.Request, backupMaxSize int64) (BackupUpload, error) {

	reader, err := r.MultipartReader()
	if err != nil {
		return BackupUpload{}, ErrBackupFile
	}
	var upload BackupUpload
	seen := make(map[string]bool, 4)
	for {
		part, err := reader.NextPart()
		//nolint:errorlint // NextPart wraps EOF when the multipart boundary is truncated.
		if err == io.EOF {
			break
		}
		if err != nil {
			return BackupUpload{}, backupReadError(err)
		}
		name := part.FormName()
		if seen[name] {
			return BackupUpload{}, ErrBackupFile
		}
		seen[name] = true
		limit := int64(1024)
		if name == "file" {
			limit = backupMaxSize
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, part, limit))
		if err != nil {
			return BackupUpload{}, backupReadError(err)
		}
		if int64(len(data)) > limit {
			return BackupUpload{}, errBackupSize
		}
		switch name {
		case "file":
			upload.data = data
		case "sections":
			if err := json.Unmarshal(data, &upload.sections); err != nil || upload.sections == nil {
				return BackupUpload{}, errBackupSelection
			}
		case "overwrite":
			text := string(data)
			if text != "true" && text != "false" {
				return BackupUpload{}, errBackupSelection
			}
			upload.overwrite = text == "true"
		case "fingerprint":
			upload.fingerprint = string(data)
		default:
			return BackupUpload{}, ErrBackupFile
		}
	}
	if len(upload.data) == 0 {
		return BackupUpload{}, ErrBackupFile
	}
	return upload, nil
}

func backupReadError(err error) error {
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return errBackupSize
	}
	return ErrBackupFile
}
