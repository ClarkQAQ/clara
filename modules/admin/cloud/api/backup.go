package adminapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"io"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"time"

	ent "clara/ent/cloud"
	"clara/internal/apperror"
	"clara/internal/secret"
	auth "clara/internal/selected/account/cloud"
	"clara/internal/selected/account/cloud/api"
	audit "clara/internal/selected/audit/cloud"
	billing "clara/internal/selected/billing/cloud"
	"clara/internal/selected/channels/cloud/api"
	toolchannel "clara/internal/selected/channels/cloud/tools"
	"clara/internal/selected/cloud/cloud/endpoint"
	relay "clara/internal/selected/models/cloud"
	"clara/internal/selected/observability/cloud/api"
	runtimesettings "clara/internal/selected/settings/cloud"
	"clara/internal/selected/storage/cloud/api"
	store "clara/internal/store/cloud"
	"clara/internal/transport"
	"connectrpc.com/connect"
)

type AdminAPI struct{ *endpoint.Context }

type BackupCounts struct {
	Section string `json:"section"`
	Total   int    `json:"total"`
	Created int    `json:"created"`
	Updated int    `json:"updated"`
	Skipped int    `json:"skipped"`
}

type backupIssue struct {
	Section  string            `json:"section"`
	Reason   string            `json:"reason"`
	ID       string            `json:"id,omitempty"`
	Blocking bool              `json:"blocking,omitempty"`
	Params   map[string]string `json:"params,omitempty"`
}

type BackupPreview struct {
	Sections       []BackupCounts `json:"sections"`
	Available      []string       `json:"available"`
	Issues         []backupIssue  `json:"issues"`
	Fingerprint    string         `json:"fingerprint"`
	Reauthenticate bool           `json:"reauthentication_required,omitempty"`
}

type backupPlan struct {
	preview       BackupPreview
	accounts      auth.AccountBackupPlan
	routing       relay.RoutingBackupPlan
	tools         toolchannel.ImportPlan
	runtimeBefore runtimesettings.Values
	runtimeAfter  runtimesettings.Values
	catalogBefore billing.Settings
	catalogAfter  billing.Settings
	logsBefore    observabilityapi.LogRetention
}

func (s AdminAPI) ExportBackup(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	ctx := store.WithoutDebugLogging(r.Context())
	actor, err := s.AdminActor(ctx, r.Header)
	if err != nil {
		s.writeBackupError(ctx, w, err)
		return
	}
	var request struct {
		Sections []string `json:"sections"`
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil || json.Unmarshal(raw, &request, json.RejectUnknownMembers(true)) != nil {
		s.writeBackupError(ctx, w, errBackupSelection)
		return
	}
	sections, err := orderedBackupSections(request.Sections, BackupSections)
	if err != nil {
		s.writeBackupError(ctx, w, err)
		return
	}
	file := BackupFile{Format: BackupFormat, Version: BackupVersion, ExportedAt: time.Now().UTC(), BillingCurrency: s.BillingService().Currency}
	var counts []BackupCounts
	err = s.Auth.DB.Read(ctx, func(tx *ent.Tx) error {
		if err := s.Auth.VerifyBackupAdmin(ctx, tx, r.Header.Get("Authorization")); err != nil {
			return err
		}
		return s.readBackupSections(ctx, tx, sections, &file, &counts)
	})
	if err != nil {
		s.writeBackupError(ctx, w, err)
		return
	}
	data, err := EncodeBackupFile(file)
	if err == nil && int64(len(data)) > s.Auth.Settings.Storage().MaxFileBytes {
		err = errBackupSize
	}
	if err == nil {
		err = s.Auth.DB.Write(ctx, func(tx *ent.Tx) error {
			return audit.Record(ctx, tx, actor, "backup.export", "backup", nil, nil, counts)
		})
	}
	if err != nil {
		s.writeBackupError(ctx, w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="clara-cloud-backup-`+file.ExportedAt.Format("20060102-150405")+`.json"`)
	_, _ = storageapi.StorageAPI{Context: s.Context}.TransferWriter(w, r).Write(data)
}

func (s AdminAPI) readBackupSections(ctx context.Context, tx *ent.Tx, sections []string, file *BackupFile, counts *[]BackupCounts) error {
	if slices.Contains(sections, BackupAccounts) {
		box, err := secret.New(s.Auth.Config.SecretsConfigKey)
		if err != nil {
			return err
		}
		values, err := s.Auth.ExportBackupAccounts(ctx, tx, box)
		if err != nil {
			return err
		}
		file.Accounts = append([]auth.BackupAccount{}, values...)
		*counts = append(*counts, BackupCounts{Section: BackupAccounts, Total: len(values)})
	}
	channels, models := slices.Contains(sections, BackupChannels), slices.Contains(sections, BackupModels)
	if channels || models {
		if s.Relay == nil {
			return errBackupUnavailable
		}
		exportChannels, exportModels, err := s.Relay.ExportBackupRouting(ctx, tx, channels, models)
		if err != nil {
			return err
		}
		if channels {
			file.Channels = append([]relay.BackupChannel{}, exportChannels...)
			*counts = append(*counts, BackupCounts{Section: BackupChannels, Total: len(exportChannels)})
		}
		if models {
			file.Models = append([]relay.BackupModel{}, exportModels...)
			*counts = append(*counts, BackupCounts{Section: BackupModels, Total: len(exportModels)})
		}
	}
	if slices.Contains(sections, backupTools) {
		svc, err := channelsapi.ChannelsAPI{Context: s.Context}.ToolChannelService()
		if err != nil {
			return err
		}
		file.Tools, err = svc.Export(ctx, tx)
		if err != nil {
			return err
		}
		*counts = append(*counts, BackupCounts{Section: backupTools, Total: len(file.Tools)})
	}
	if slices.Contains(sections, BackupRuntime) {
		if s.Auth.Settings == nil {
			return errBackupUnavailable
		}
		value, err := s.Auth.Settings.ReadInTx(ctx, tx, false)
		if err != nil {
			return err
		}
		file.Runtime = &backupRuntimeSettings{
			Overrides: &value.Overrides, Account: value.Account, Agent: value.Agent, Storage: value.Storage,
		}
		*counts = append(*counts, BackupCounts{Section: BackupRuntime, Total: 1})
	}
	if slices.Contains(sections, BackupCatalog) {
		catalog, err := s.BillingService().CatalogInTx(ctx, tx, false)
		if err != nil {
			return err
		}
		catalog.PaymentVersion = nil
		file.Catalog = &catalog
		*counts = append(*counts, BackupCounts{Section: BackupCatalog, Total: 1})
	}
	if slices.Contains(sections, backupLogs) {
		value, err := observabilityapi.ObservabilityAPI{Context: s.Context}.ReadLogRetention(ctx, tx, false)
		if err != nil {
			return err
		}
		file.LogRetention = &value
		*counts = append(*counts, BackupCounts{Section: backupLogs, Total: 1})
	}
	return nil
}

func (s AdminAPI) UploadBackup(w http.ResponseWriter, r *http.Request, apply bool) {
	w.Header().Set("Cache-Control", "private, no-store")
	ctx := store.WithoutDebugLogging(r.Context())
	actor, err := s.AdminActor(ctx, r.Header)
	if err != nil {
		s.writeBackupError(ctx, w, err)
		return
	}
	r = s.UploadRequest(w, r)
	upload, err := ReadBackupUpload(w, r, s.Auth.Settings.Storage().MaxFileBytes)
	if err != nil {
		if transport.WriteUploadError(w, r) {
			return
		}
		s.writeBackupError(ctx, w, err)
		return
	}
	file, err := DecodeBackupFile(upload.data)
	if err != nil {
		s.writeBackupError(ctx, w, err)
		return
	}
	available := file.Available()
	if !apply && upload.sections == nil {
		upload.sections = available
	}
	sections, err := orderedBackupSections(upload.sections, available)
	if err != nil {
		s.writeBackupError(ctx, w, err)
		return
	}
	if apply && len(upload.fingerprint) != sha256.Size*2 {
		s.writeBackupError(ctx, w, errBackupSelection)
		return
	}
	if !slices.Contains(sections, BackupAccounts) {
		file.Accounts = nil
	}
	if !slices.Contains(sections, BackupChannels) {
		file.Channels = nil
	}
	if !slices.Contains(sections, BackupModels) {
		file.Models = nil
	}
	if !slices.Contains(sections, backupTools) {
		file.Tools = nil
	}
	if !slices.Contains(sections, BackupRuntime) {
		file.Runtime = nil
	}
	if !slices.Contains(sections, BackupCatalog) {
		file.Catalog = nil
	}
	if !slices.Contains(sections, backupLogs) {
		file.LogRetention = nil
	}
	selectedRouting := file.Channels != nil || file.Models != nil
	if (selectedRouting && s.Relay == nil) || (file.Runtime != nil && s.Auth.Settings == nil) {
		s.writeBackupError(ctx, w, errBackupUnavailable)
		return
	}
	box, err := secret.New(s.Auth.Config.SecretsConfigKey)
	if err != nil {
		s.writeBackupError(ctx, w, err)
		return
	}
	fileDigest := sha256.Sum256(upload.data)
	var plan backupPlan
	prepare := func(tx *ent.Tx, lock bool) error {
		plan, err = s.planBackup(ctx, tx, actor, box, file, available, upload.overwrite, lock)
		if err != nil {
			return err
		}
		var runtimeRevision, catalogRevision int64
		if file.Runtime != nil {
			runtimeRevision = plan.runtimeBefore.Revision
		}
		if file.Catalog != nil {
			catalogRevision = plan.catalogBefore.Revision
		}
		fingerprint, err := json.Marshal(struct {
			File      [sha256.Size]byte
			Actor     audit.Actor
			Sections  []string
			Overwrite bool
			Accounts  string
			Routing   string
			Tools     map[string]int64
			Runtime   int64
			Catalog   int64
			Log       observabilityapi.LogRetention
			Preview   BackupPreview
		}{fileDigest, actor, sections, upload.overwrite, plan.accounts.Fingerprint, plan.routing.Fingerprint, plan.tools.Existing,
			runtimeRevision, catalogRevision, plan.logsBefore, plan.preview}, json.Deterministic(true), jsonv1.FormatDurationAsNano(true))
		if err != nil {
			return err
		}
		sum := sha256.Sum256(fingerprint)
		plan.preview.Fingerprint = hex.EncodeToString(sum[:])
		return nil
	}
	if !apply {
		err = s.Auth.DB.Read(ctx, func(tx *ent.Tx) error { return prepare(tx, false) })
		if err != nil {
			s.writeBackupError(ctx, w, err)
			return
		}
		writeBackupPreview(w, http.StatusOK, "", plan.preview)
		return
	}
	write := func(run func(*ent.Tx) error) error {
		return s.Auth.DB.Write(ctx, func(tx *ent.Tx) error {
			if err := s.Auth.DB.LockInstallation(ctx, tx); err != nil {
				return err
			}
			return run(tx)
		})
	}
	if selectedRouting {
		write = func(run func(*ent.Tx) error) error { return s.Relay.WriteBackup(ctx, run) }
	}
	var addDefaults func(*ent.Tx, string) error
	var cleanup func(error) error
	if file.Accounts != nil && s.Blobs != nil {
		addDefaults, cleanup = s.Blobs.AccountDefaults(ctx)
	}
	var next runtimesettings.Values
	err = write(func(tx *ent.Tx) error {
		if err := s.Auth.VerifyBackupAdmin(ctx, tx, r.Header.Get("Authorization")); err != nil {
			return err
		}
		if err := prepare(tx, true); err != nil {
			return err
		}
		if upload.fingerprint != plan.preview.Fingerprint {
			return errBackupChanged
		}
		if slices.ContainsFunc(plan.preview.Issues, func(issue backupIssue) bool { return issue.Blocking }) {
			return errBackupBlocked
		}
		if err := plan.tools.Apply(ctx, tx, box); err != nil {
			return err
		}
		if file.Runtime != nil {
			var err error
			next, err = s.Auth.Settings.RestoreInTx(ctx, tx, plan.runtimeBefore, plan.runtimeAfter)
			if err != nil {
				return err
			}
		}
		if file.Catalog != nil {
			if _, err := s.BillingService().RestoreCatalog(ctx, tx, plan.catalogBefore, plan.catalogAfter); err != nil {
				return err
			}
		}
		if file.Accounts != nil {
			if err := s.Auth.ApplyBackupAccounts(ctx, tx, box, plan.accounts, func(id string) error {
				if addDefaults != nil {
					return addDefaults(tx, id)
				}
				return nil
			}); err != nil {
				return err
			}
		}
		if selectedRouting {
			if err := s.Relay.ApplyBackupRouting(ctx, tx, plan.routing); err != nil {
				return err
			}
		}
		if file.LogRetention != nil {
			if err := (observabilityapi.ObservabilityAPI{Context: s.Context}).WriteLogRetention(ctx, tx, plan.logsBefore, *file.LogRetention); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, actor, "backup.import", "backup", nil, nil, plan.preview.Sections)
	})
	if cleanup != nil {
		err = cleanup(err)
	}
	if err != nil {
		if errors.Is(err, errBackupChanged) || errors.Is(err, errBackupBlocked) {
			reason, _ := apperror.Details(err)
			writeBackupPreview(w, http.StatusConflict, reason.Reason, plan.preview)
			return
		}
		s.writeBackupError(ctx, w, err)
		return
	}
	if file.Runtime != nil {
		s.Auth.Settings.PublishCommitted(next)
		s.Devices.SyncSSHSettings(s.Auth.Settings)
	}
	if s.Agents != nil && (file.Catalog != nil || file.Runtime != nil && next.Agent != plan.runtimeBefore.Agent) {
		s.Agents.NotifyLimitsChanged()
	}
	if file.Accounts != nil {
		_, err := s.Auth.Authenticate(ctx, r.Header.Get("Authorization"))
		plan.preview.Reauthenticate = errors.Is(err, auth.ErrCredentials)
	}
	writeBackupPreview(w, http.StatusOK, "", plan.preview)
}

var (
	errBackupChanged = apperror.New("backup_changed", "The target changed. Preview the backup again")
	errBackupBlocked = apperror.New("backup_blocked", "Resolve the backup issues before importing")
)

func (s AdminAPI) planBackup(ctx context.Context, tx *ent.Tx, actor audit.Actor, box *secret.Box, file BackupFile, available []string, overwrite, lock bool) (backupPlan, error) {
	plan := backupPlan{preview: BackupPreview{Sections: make([]BackupCounts, 0, len(available)), Available: available, Issues: []backupIssue{}}}
	var err error
	// Request logging and runtime settings can both lock accounts for billing.
	// Lock the settings before any account or billing writes in the import.
	if file.Runtime != nil {
		plan.runtimeBefore, err = s.Auth.Settings.ReadInTx(ctx, tx, lock)
		if err != nil {
			return plan, err
		}
	}
	if file.Catalog != nil {
		plan.catalogBefore, err = s.BillingService().CatalogInTx(ctx, tx, lock)
		if err != nil {
			return plan, err
		}
	}
	if file.LogRetention != nil {
		plan.logsBefore, err = observabilityapi.ObservabilityAPI{Context: s.Context}.ReadLogRetention(ctx, tx, lock)
		if err != nil {
			return plan, err
		}
	}
	if file.Accounts != nil {
		plan.accounts, err = s.Auth.PlanBackupAccounts(ctx, tx, box, actor, file.Accounts, overwrite, s.OIDC.Issuers(), accountapi.AccountAPI{Context: s.Context}.RequestPasskeys(ctx).RPID())
		if err != nil {
			return plan, err
		}
		plan.preview.Sections = append(plan.preview.Sections, BackupCounts{
			Section: BackupAccounts, Total: len(file.Accounts), Created: plan.accounts.Created, Updated: plan.accounts.Updated, Skipped: plan.accounts.Skipped,
		})
		for _, issue := range plan.accounts.Issues {
			plan.preview.Issues = append(plan.preview.Issues, backupIssue{Section: BackupAccounts, ID: issue.ID, Reason: issue.Reason, Blocking: issue.Blocking})
		}
	}
	if file.Channels != nil || file.Models != nil {
		plan.routing, err = s.Relay.PlanBackupRouting(ctx, tx, file.Channels, file.Models, overwrite, file.BillingCurrency)
		if err != nil {
			return plan, err
		}
		if file.Channels != nil {
			plan.preview.Sections = append(plan.preview.Sections, BackupCounts{
				Section: BackupChannels, Total: len(file.Channels), Created: plan.routing.ChannelCreated, Updated: plan.routing.ChannelUpdated, Skipped: plan.routing.ChannelSkipped,
			})
		}
		if file.Models != nil {
			plan.preview.Sections = append(plan.preview.Sections, BackupCounts{
				Section: BackupModels, Total: len(file.Models), Created: plan.routing.ModelCreated, Updated: plan.routing.ModelUpdated, Skipped: plan.routing.ModelSkipped,
			})
		}
		for _, issue := range plan.routing.Issues {
			plan.preview.Issues = append(plan.preview.Issues, backupIssue{
				Section: issue.Section, ID: issue.ID, Reason: issue.Reason, Blocking: issue.Blocking, Params: issue.Params,
			})
		}
	}
	if file.Tools != nil {
		plan.tools, err = toolchannel.PlanImport(ctx, tx, file.Tools, overwrite)
		if err != nil {
			detail, ok := apperror.Details(err)
			if !ok {
				return plan, err
			}
			plan.preview.Issues = append(plan.preview.Issues, backupIssue{Section: backupTools, Reason: detail.Reason, Blocking: true})
		}
		if len(file.Tools) > 0 && file.BillingCurrency != s.BillingService().Currency {
			plan.preview.Issues = append(plan.preview.Issues, backupIssue{Section: backupTools, Reason: "backup_runtime_currency_mismatch", Blocking: true, Params: map[string]string{"source": file.BillingCurrency, "target": s.BillingService().Currency}})
		}
		plan.preview.Sections = append(plan.preview.Sections, BackupCounts{Section: backupTools, Total: len(file.Tools), Created: plan.tools.Created, Updated: plan.tools.Updated, Skipped: plan.tools.Skipped})
	}
	if file.Runtime != nil {
		value := file.Runtime
		candidate := runtimesettings.Values{Revision: plan.runtimeBefore.Revision,
			Account: value.Account, Agent: value.Agent, Storage: value.Storage}
		candidate.Overrides = plan.runtimeBefore.Overrides
		if value.Overrides != nil {
			candidate.Overrides = *value.Overrides
		}
		plan.runtimeAfter, err = candidate.Normalized()
		if err != nil {
			detail, _ := apperror.Details(err)
			plan.preview.Issues = append(plan.preview.Issues, backupIssue{Section: BackupRuntime, Reason: detail.Reason, Params: detail.Params, Blocking: true})
		}
		plan.preview.Sections = append(plan.preview.Sections, settingsBackupCounts(BackupRuntime, reflect.DeepEqual(plan.runtimeBefore, plan.runtimeAfter)))
	}
	if file.Catalog != nil {
		plan.catalogAfter = file.Catalog.Clone()
		plan.catalogAfter.Revision = plan.catalogBefore.Revision
		plan.catalogAfter.PaymentVersion = plan.catalogBefore.PaymentVersion
		if err = plan.catalogAfter.Normalize(); err == nil {
			err = s.BillingService().ValidateContainerTargets(ctx, tx, plan.catalogAfter, false)
		}
		if err != nil {
			detail, ok := apperror.Details(err)
			if !ok {
				return plan, err
			}
			plan.preview.Issues = append(plan.preview.Issues, backupIssue{Section: BackupCatalog, Reason: detail.Reason, Params: detail.Params, Blocking: true})
		}
		referenced, err := plan.catalogAfter.ValidateToolChannels(ctx, tx, plan.tools.Pending)
		if err != nil {
			if !errors.Is(err, billing.ErrToolChannel) {
				return plan, err
			}
			plan.preview.Issues = append(plan.preview.Issues, backupIssue{Section: BackupCatalog, Reason: "billing_tool_channel_invalid", Blocking: true})
		}
		if plan.tools.Existing == nil {
			plan.tools.Existing = referenced
		} else {
			maps.Copy(plan.tools.Existing, referenced)
		}
		currency := s.BillingService().Currency
		if (len(file.Catalog.Tiers) > 0 || len(file.Catalog.Topups) > 0) && file.BillingCurrency != currency {
			plan.preview.Issues = append(plan.preview.Issues, backupIssue{Section: BackupCatalog, Reason: "backup_runtime_currency_mismatch", Blocking: true,
				Params: map[string]string{"source": file.BillingCurrency, "target": currency}})
		}
		plan.preview.Sections = append(plan.preview.Sections, settingsBackupCounts(BackupCatalog, reflect.DeepEqual(plan.catalogBefore, plan.catalogAfter)))
	}
	if file.LogRetention != nil {
		if !file.LogRetention.Valid() {
			plan.preview.Issues = append(plan.preview.Issues, backupIssue{Section: backupLogs, Reason: "backup_log_retention_invalid", Blocking: true})
		}
		plan.preview.Sections = append(plan.preview.Sections, settingsBackupCounts(backupLogs, plan.logsBefore == *file.LogRetention))
	}
	return plan, nil
}

func settingsBackupCounts(section string, unchanged bool) BackupCounts {
	if unchanged {
		return BackupCounts{Section: section, Total: 1, Skipped: 1}
	}
	return BackupCounts{Section: section, Total: 1, Updated: 1}
}

func writeBackupPreview(w http.ResponseWriter, status int, reason string, result BackupPreview) {
	if reason != "" {
		w.Header().Set(apperror.HTTPCodeHeader, reason)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.MarshalWrite(w, result)
}

func (s AdminAPI) writeBackupError(ctx context.Context, w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	switch {
	case errors.Is(err, errBackupSize):
		status = http.StatusRequestEntityTooLarge
	case errors.Is(err, errBackupUnavailable):
		status = http.StatusServiceUnavailable
	case errors.Is(err, errBackupSelection), errors.Is(err, errBackupVersion), errors.Is(err, ErrBackupFile):
	default:
		var rpc *connect.Error
		if !errors.As(err, &rpc) {
			err = s.RPCError(ctx, err)
		}
		status = http.StatusInternalServerError
		switch connect.CodeOf(err) {
		case connect.CodeUnauthenticated:
			status = http.StatusUnauthorized
		case connect.CodePermissionDenied:
			status = http.StatusForbidden
		case connect.CodeInvalidArgument:
			status = http.StatusBadRequest
		case connect.CodeFailedPrecondition, connect.CodeAlreadyExists, connect.CodeAborted:
			status = http.StatusConflict
		case connect.CodeUnavailable:
			status = http.StatusServiceUnavailable
		}
	}
	if detail, ok := apperror.Details(err); ok {
		apperror.WriteHTTP(w, status, detail.Reason, apperror.PublicMessage(err))
		return
	}
	apperror.WriteHTTP(w, status, "backup_unavailable", http.StatusText(status))
}
