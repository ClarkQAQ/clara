package server

import (
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"slices"
	"time"

	"clara/internal/apperror"
	"clara/internal/auth"
	"clara/internal/billing"
	"clara/internal/relay"
	"clara/internal/runtimesettings"
	"clara/internal/toolchannel"
)

const (
	backupFormat  = "clara-cloud-backup"
	backupVersion = 1
	backupMaxSize = 32 << 20

	backupAccounts = "accounts"
	backupChannels = "model_channels"
	backupModels   = "models"
	backupTools    = "tool_channels"
	backupRuntime  = "runtime_settings"
	backupCatalog  = "billing_catalog"
	backupLogs     = "log_retention"
)

var (
	backupSections       = []string{backupAccounts, backupChannels, backupModels, backupTools, backupRuntime, backupCatalog, backupLogs}
	errBackupFile        = apperror.New("backup_invalid_file", "The backup file is invalid")
	errBackupVersion     = apperror.New("backup_version_unsupported", "This backup version is not supported")
	errBackupSelection   = apperror.New("backup_invalid_selection", "Select one or more available backup sections")
	errBackupSize        = apperror.New("backup_too_large", "The backup exceeds 32 MiB")
	errBackupUnavailable = apperror.New("backup_unavailable", "The selected backup operation is unavailable")
)

type backupFile struct {
	Format          string                 `json:"format"`
	Version         int                    `json:"version"`
	ExportedAt      time.Time              `json:"exported_at"`
	BillingCurrency string                 `json:"billing_currency"`
	Accounts        []auth.BackupAccount   `json:"accounts,omitzero"`
	Channels        []relay.BackupChannel  `json:"model_channels,omitzero"`
	Models          []relay.BackupModel    `json:"models,omitzero"`
	Tools           []toolchannel.Backup   `json:"tool_channels,omitzero"`
	Runtime         *backupRuntimeSettings `json:"runtime_settings,omitzero"`
	Catalog         *billing.Settings      `json:"billing_catalog,omitzero"`
	LogRetention    *logRetention          `json:"log_retention,omitzero"`
}

type backupRuntimeSettings struct {
	Overrides *runtimesettings.Limits `json:"limit_overrides,omitzero"`
	Account   runtimesettings.Account `json:"account"`
	Agent     runtimesettings.Agent   `json:"agent"`
	Storage   runtimesettings.Storage `json:"storage"`
}

func (b backupFile) available() []string {
	sections := make([]string, 0, len(backupSections))
	if b.Accounts != nil {
		sections = append(sections, backupAccounts)
	}
	if b.Channels != nil {
		sections = append(sections, backupChannels)
	}
	if b.Models != nil {
		sections = append(sections, backupModels)
	}
	if b.Tools != nil {
		sections = append(sections, backupTools)
	}
	if b.Runtime != nil {
		sections = append(sections, backupRuntime)
	}
	if b.Catalog != nil {
		sections = append(sections, backupCatalog)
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

func decodeBackupFile(data []byte) (backupFile, error) {
	var header struct {
		Format  string `json:"format"`
		Version int    `json:"version"`
	}
	if err := json.Unmarshal(data, &header); err != nil || header.Format != backupFormat || header.Version == 0 {
		return backupFile{}, errBackupFile
	}
	if header.Version != backupVersion {
		return backupFile{}, errBackupVersion
	}
	var file backupFile
	if err := json.Unmarshal(data, &file, json.RejectUnknownMembers(true), jsonv1.FormatDurationAsNano(true)); err != nil || file.ExportedAt.IsZero() || len(file.available()) == 0 {
		return backupFile{}, errBackupFile
	}
	return file, nil
}

func encodeBackupFile(file backupFile) ([]byte, error) {
	return json.Marshal(file, jsonv1.FormatDurationAsNano(true))
}

type backupUpload struct {
	data        []byte
	sections    []string
	overwrite   bool
	fingerprint string
}

func readBackupUpload(w http.ResponseWriter, r *http.Request) (backupUpload, error) {
	const formMargin = 16 << 10
	r.Body = http.MaxBytesReader(w, r.Body, backupMaxSize+formMargin)
	reader, err := r.MultipartReader()
	if err != nil {
		return backupUpload{}, errBackupFile
	}
	var upload backupUpload
	seen := make(map[string]bool, 4)
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return backupUpload{}, backupReadError(err)
		}
		name := part.FormName()
		if seen[name] {
			return backupUpload{}, errBackupFile
		}
		seen[name] = true
		limit := int64(1024)
		if name == "file" {
			limit = backupMaxSize
		}
		data, err := io.ReadAll(io.LimitReader(part, limit+1))
		if err != nil {
			return backupUpload{}, backupReadError(err)
		}
		if int64(len(data)) > limit {
			return backupUpload{}, errBackupSize
		}
		switch name {
		case "file":
			upload.data = data
		case "sections":
			if err := json.Unmarshal(data, &upload.sections); err != nil || upload.sections == nil {
				return backupUpload{}, errBackupSelection
			}
		case "overwrite":
			text := string(data)
			if text != "true" && text != "false" {
				return backupUpload{}, errBackupSelection
			}
			upload.overwrite = text == "true"
		case "fingerprint":
			upload.fingerprint = string(data)
		default:
			return backupUpload{}, errBackupFile
		}
	}
	if len(upload.data) == 0 {
		return backupUpload{}, errBackupFile
	}
	return upload, nil
}

func backupReadError(err error) error {
	var size *http.MaxBytesError
	if errors.As(err, &size) {
		return errBackupSize
	}
	return errBackupFile
}
