package cloud

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"

	ent "clara/ent/cloud"
	"clara/ent/cloud/account"
	"clara/ent/cloud/accountmfa"
	"clara/ent/cloud/accountpreference"
	"clara/ent/cloud/agenttickrun"
	"clara/ent/cloud/agentticksubscription"
	"clara/ent/cloud/apikey"
	"clara/ent/cloud/archivejob"
	"clara/ent/cloud/automation"
	"clara/ent/cloud/automationmessage"
	"clara/ent/cloud/automationrun"
	"clara/ent/cloud/billingadjustment"
	"clara/ent/cloud/billingcharge"
	"clara/ent/cloud/billingorder"
	"clara/ent/cloud/billingpreference"
	"clara/ent/cloud/billingsubscription"
	"clara/ent/cloud/channelbinding"
	"clara/ent/cloud/channeldelivery"
	"clara/ent/cloud/channelpairing"
	"clara/ent/cloud/desktopdevice"
	"clara/ent/cloud/device"
	"clara/ent/cloud/hostedterminal"
	"clara/ent/cloud/librarybookmark"
	"clara/ent/cloud/oidcidentity"
	"clara/ent/cloud/passkey"
	"clara/ent/cloud/requestlog"
	"clara/ent/cloud/residentagent"
	"clara/ent/cloud/residentevent"
	"clara/ent/cloud/session"
	"clara/ent/cloud/sharelink"
	"clara/ent/cloud/sshkey"
	"clara/ent/cloud/storagegrant"
	"clara/ent/cloud/trashitem"
	"clara/ent/cloud/trusteddevice"
	"clara/internal/selected/account/cloud/profiles"
	"clara/internal/store/entutil"
	"clara/internal/store/pagechange"
)

type pageWatchers struct {
	mu    sync.Mutex
	pages map[*PageChanges]struct{}
}

// Notifications name state to reread. A slow reader can coalesce repeated
// changes to the same topic without losing changes to other topics.
type PageChanges struct {
	registry *pageWatchers
	account  string
	admin    bool
	wake     chan struct{}
	topics   map[string]struct{}
}

func (s *Store) WatchPageChanges(account string) *PageChanges {
	p := &PageChanges{registry: &s.pages, account: account, wake: make(chan struct{}, 1), topics: make(map[string]struct{})}
	s.pages.mu.Lock()
	defer s.pages.mu.Unlock()
	if s.pages.pages == nil {
		s.pages.pages = make(map[*PageChanges]struct{})
	}
	s.pages.pages[p] = struct{}{}
	return p
}

func (p *PageChanges) SetAdmin(admin bool) {
	p.registry.mu.Lock()
	defer p.registry.mu.Unlock()
	p.admin = admin
}

func (p *PageChanges) Close() {
	p.registry.mu.Lock()
	defer p.registry.mu.Unlock()
	delete(p.registry.pages, p)
}

func (p *PageChanges) Ready() <-chan struct{} { return p.wake }

func (p *PageChanges) Take() []string {
	p.registry.mu.Lock()
	defer p.registry.mu.Unlock()
	topics := slices.Sorted(maps.Keys(p.topics))
	clear(p.topics)
	return topics
}

func (s *Store) NotifyPage(account, topic string) {
	if topic == "channels" || topic == "containers" {
		s.watches.notify(eventTopic{pageTopic: topic})
	}
	s.pages.mu.Lock()
	defer s.pages.mu.Unlock()
	for p := range s.pages.pages {
		name := topic
		if strings.HasPrefix(topic, "admin-") {
			if !p.admin {
				continue
			}
		} else if account != "" && p.account != account {
			if !p.admin {
				continue
			}
			switch topic {
			case "profile":
				name = "admin-accounts"
			case "devices", "terminals":
				name = "admin-devices"
			case "billing":
				name = "admin-billing"
			default:
				continue
			}
		}
		if _, exists := p.topics[name]; exists {
			continue
		}
		p.topics[name] = struct{}{}
		select {
		case p.wake <- struct{}{}:
		default:
		}
	}
}

func (s *Store) NotifyPageAfterCommit(tx *ent.Tx, account, topic string) {
	tx.OnCommit(func(next ent.Committer) ent.Committer {
		return ent.CommitFunc(func(ctx context.Context, tx *ent.Tx) error {
			if err := next.Commit(ctx, tx); err != nil {
				return err
			}
			s.NotifyPage(account, topic)
			return nil
		})
	})
}

func (s *Store) WatchRequestChanges() (<-chan struct{}, func()) {
	return s.watches.subscribe(eventTopic{requestLogs: true})
}

type pageMutation interface {
	ent.Mutation
	Client() *ent.Client
	Tx() (*ent.Tx, error)
}

type pageSource = pagechange.Source

func (s *Store) initPageChanges() {
	for _, source := range extraChanges {
		source().Attach(s.Client, s.pageMutation)
	}
	s.ChannelDelivery.Use(s.deliveryMutation)
	s.RequestChange.Use(func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
			v, err := next.Mutate(ctx, m)
			if err == nil && entutil.AffectedRows(v) {
				entutil.AfterCommit(m.(pageMutation), func() { s.watches.notify(eventTopic{requestLogs: true}) })
			}
			return v, err
		})
	})
	for _, client := range []interface{ Use(...ent.Hook) }{
		s.AccountPreference, s.Automation, s.AutomationRun, s.AutomationMessage,
		s.ResidentAgent, s.ResidentEvent, s.Run, s.AgentTickRun, s.AgentTickSubscription, s.ArchiveJob, s.LibraryBookmark,
		s.Device, s.DesktopDevice, s.SSHKey, s.HostedTerminal, s.ContainerState, s.ChannelPairing, s.ChannelBinding,
		s.BillingOrder, s.BillingPreference, s.BillingSubscription, s.BillingCharge, s.BillingAdjustment, s.BillingCatalog,
		s.ManagedModel, s.ModelChannel, s.ModelPrice, s.ToolChannel, s.RuntimeSetting,
		s.Account, s.Session, s.TrustedDevice, s.AccountMFA, s.OIDCIdentity, s.Passkey, s.APIKey,
		s.ShareLink, s.StorageGrant, s.TrashItem, s.Blob, s.StorageChange, s.MessageFeedback,
		s.AuditEntry, s.RequestLog, s.AuditSetting, s.RequestSetting, s.RedemptionCode, s.PaymentApplication,
	} {
		client.Use(s.pageMutation)
	}
}

// A receipt may change without a timeline entry, for example when retiring a
// bot. Removing the head of a queue can also unblock a different conversation.
func (s *Store) deliveryMutation(next ent.Mutator) ent.Mutator {
	return ent.MutateFunc(func(ctx context.Context, mutation ent.Mutation) (ent.Value, error) {
		m := mutation.(*ent.ChannelDeliveryMutation)
		deleting := m.Op().Is(ent.OpDelete | ent.OpDeleteOne)
		if m.Op().Is(ent.OpCreate) {
			binding, _ := m.BindingID()
			v, err := next.Mutate(ctx, mutation)
			if err == nil && binding != "" && entutil.AffectedRows(v) {
				entutil.AfterCommit(m, func() { s.watches.notify(eventTopic{channelBindingID: binding}) })
			}
			return v, err
		}
		if _, changed := m.State(); !deleting && !changed {
			return next.Mutate(ctx, mutation)
		}
		ids, err := m.IDs(ctx)
		if err != nil {
			return nil, err
		}
		bindings := make(map[string]bool)
		if deleting {
			for batch := range slices.Chunk(ids, 500) {
				keys, err := m.Client().ChannelDelivery.Query().Where(channeldelivery.IDIn(batch...)).Select(channeldelivery.FieldBindingID).Strings(ctx)
				if err != nil {
					return nil, err
				}
				for _, key := range keys {
					bindings[key] = true
				}
			}
		}
		v, err := next.Mutate(ctx, mutation)
		if err == nil && entutil.AffectedRows(v) {
			entutil.AfterCommit(m, func() {
				for _, id := range ids {
					s.watches.notify(eventTopic{deliveryID: id})
				}
				for binding := range bindings {
					s.watches.notify(eventTopic{channelBindingID: binding})
				}
			})
		}
		return v, err
	})
}

func deviceTargetsChanged(mutation pageMutation) bool {
	switch m := mutation.(type) {
	case *ent.AccountMutation:
		_, disabled := m.Disabled()
		return disabled || m.Op().Is(ent.OpDelete|ent.OpDeleteOne)
	case *ent.DeviceMutation:
		_, revision := m.AddedRevision()
		_, changed := m.Revision()
		_, enabled := m.Enabled()
		_, key := m.KeyID()
		return !m.Op().Is(ent.OpUpdate|ent.OpUpdateOne) || revision || changed || enabled || key
	case *ent.SessionMutation:
		return profiles.SessionIdentityChanged(m)
	}
	return false
}

func (s *Store) pageMutation(next ent.Mutator) ent.Mutator {
	return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
		mutation := m.(pageMutation)
		topics, owners, err := s.pageTargets(ctx, mutation)
		if err != nil {
			return nil, err
		}
		v, err := next.Mutate(ctx, m)
		targets := deviceTargetsChanged(mutation)
		if err == nil && (len(owners) != 0 || targets) && entutil.AffectedRows(v) {
			entutil.AfterCommit(mutation, func() {
				if targets {
					s.watches.notify(eventTopic{deviceTargets: true})
				}
				for _, account := range owners {
					for _, topic := range topics {
						s.NotifyPage(account, topic)
					}
				}
			})
		}
		return v, err
	})
}

func (s *Store) pageTargets(ctx context.Context, mutation pageMutation) ([]string, []string, error) {
	if entry, ok := mutation.(*ent.AuditEntryMutation); ok {
		if entry.Op().Is(ent.OpDelete | ent.OpDeleteOne) {
			return []string{"admin-audit", "security-history"}, []string{""}, nil
		}
		action, _ := entry.Action()
		if id, _ := entry.TargetID(); id != "" && strings.HasPrefix(action, "account.") {
			return []string{"admin-audit", "security-history"}, []string{id}, nil
		}
		return []string{"admin-audit"}, []string{""}, nil
	}
	m, ok := mutation.(*ent.AccountMutation)
	if !ok {
		topic, owners, err := s.pageOwners(ctx, mutation)
		switch mutation.(type) {
		case *ent.BillingCatalogMutation, *ent.BillingSubscriptionMutation:
			// Model visibility and storage quotas both depend on the effective tier.
			return []string{topic, "models", "library", "channels"}, owners, err
		}
		return []string{topic}, owners, err
	}
	if !m.Op().Is(ent.OpUpdate | ent.OpUpdateOne) {
		return []string{"admin-accounts"}, []string{""}, nil
	}
	var topics []string
	for _, field := range append(m.Fields(), m.ClearedFields()...) {
		switch field {
		case account.FieldSpeechVoice:
			topics = append(topics, "voice")
		case account.FieldBillingBalance:
			topics = append(topics, "billing")
		case account.FieldEmail, account.FieldDisplayName, account.FieldNostrPubkey, account.FieldAdmin, account.FieldDetailsLive, account.FieldDisabled, account.FieldPasswordHash:
			if !slices.Contains(topics, "profile") {
				topics = append(topics, "profile")
			}
		}
	}
	if len(topics) == 0 {
		return nil, nil, nil
	}
	ids, err := m.IDs(ctx)
	return topics, ids, err
}

// Resolve owners before deletes and bulk changes, while their predicates
// still match. Inserts normally carry their account ID and require no read.
func mutationOwners[ID comparable](ctx context.Context, m interface {
	pageMutation
	IDs(context.Context) ([]ID, error)
}, topic string, query func(*ent.Client, []ID) ([]string, error)) (string, []string, error) {
	if m.Op().Is(ent.OpCreate) {
		if account, ok := m.Field("account_id"); ok && account != "" {
			return topic, []string{account.(string)}, nil
		}
		return topic, nil, nil
	}
	ids, err := m.IDs(ctx)
	if err != nil {
		return topic, nil, err
	}
	owners := make(map[string]struct{})
	// Keep each IN clause within SQLite's parameter budget.
	for part := range slices.Chunk(ids, 500) {
		accounts, err := query(m.Client(), part)
		if err != nil {
			return topic, nil, err
		}
		for _, id := range accounts {
			if id != "" {
				owners[id] = struct{}{}
			}
		}
	}
	return topic, slices.Collect(maps.Keys(owners)), nil
}

func (s *Store) pageOwners(ctx context.Context, mutation pageMutation) (string, []string, error) {
	if source := extraChanges[mutation.Type()]; source != nil {
		m := mutation.(interface {
			pageMutation
			IDs(context.Context) ([]string, error)
		})
		return mutationOwners(ctx, m, source().Topic, func(c *ent.Client, ids []string) ([]string, error) { return source().Owners(ctx, c, ids) })
	}
	switch m := mutation.(type) {
	case *ent.APIKeyMutation:
		return mutationOwners(ctx, m, "api-key", func(c *ent.Client, ids []string) ([]string, error) {
			return c.APIKey.Query().Where(apikey.IDIn(ids...)).Select(apikey.FieldAccountID).Strings(ctx)
		})
	case *ent.RequestLogMutation:
		if m.Op().Is(ent.OpUpdate | ent.OpUpdateOne) {
			if _, finished := m.FinishedAt(); !finished {
				return "", nil, nil
			}
		}
		return mutationOwners(ctx, m, "usage", func(c *ent.Client, ids []int64) ([]string, error) {
			return c.RequestLog.Query().Where(requestlog.IDIn(ids...)).Select(requestlog.FieldAccountID).Strings(ctx)
		})
	case *ent.ShareLinkMutation:
		if id, ok := m.OwnerID(); ok {
			return "sharing", []string{id}, nil
		}
		return mutationOwners(ctx, m, "sharing", func(c *ent.Client, ids []int64) ([]string, error) {
			return c.ShareLink.Query().Where(sharelink.IDIn(ids...)).Select(sharelink.FieldOwnerID).Strings(ctx)
		})
	case *ent.StorageGrantMutation:
		if id, ok := m.OwnerID(); ok {
			return "sharing", []string{id}, nil
		}
		return mutationOwners(ctx, m, "sharing", func(c *ent.Client, ids []int) ([]string, error) {
			return c.StorageGrant.Query().Where(storagegrant.IDIn(ids...)).Select(storagegrant.FieldOwnerID).Strings(ctx)
		})
	case *ent.TrashItemMutation:
		return mutationOwners(ctx, m, "library", func(c *ent.Client, ids []string) ([]string, error) {
			return c.TrashItem.Query().Where(trashitem.IDIn(ids...)).Select(trashitem.FieldAccountID).Strings(ctx)
		})
	case *ent.MessageFeedbackMutation:
		return "admin-feedback", []string{""}, nil
	case *ent.RedemptionCodeMutation:
		return "admin-redemptions", []string{""}, nil
	case *ent.BlobMutation, *ent.StorageChangeMutation:
		return "admin-blobs", []string{""}, nil
	case *ent.AuditSettingMutation:
		if _, ok := m.Days(); ok {
			return "admin-retention", []string{""}, nil
		}
	case *ent.RequestSettingMutation:
		_, days := m.Days()
		_, entries := m.MaxEntries()
		_, bodies := m.RecordBodies()
		_, size := m.BodyLimitBytes()
		if days || entries || bodies || size {
			return "admin-retention", []string{""}, nil
		}
	case *ent.SessionMutation:
		if !profiles.SessionIdentityChanged(m) {
			return "", nil, nil
		}
		// A bulk revoke normally needs no session reads. If the first page
		// connects before commit, refresh its list without exposing any IDs.
		if m.Op().Is(ent.OpDelete) {
			s.pages.mu.Lock()
			empty := len(s.pages.pages) == 0
			s.pages.mu.Unlock()
			if empty {
				return "sessions", []string{""}, nil
			}
		}
		return mutationOwners(ctx, m, "sessions", func(c *ent.Client, ids []string) ([]string, error) {
			return c.Session.Query().Where(session.IDIn(ids...)).Select(session.FieldAccountID).Strings(ctx)
		})
	case *ent.TrustedDeviceMutation:
		return mutationOwners(ctx, m, "sessions", func(c *ent.Client, ids []string) ([]string, error) {
			return c.TrustedDevice.Query().Where(trusteddevice.IDIn(ids...)).Select(trusteddevice.FieldAccountID).Strings(ctx)
		})
	case *ent.AccountMFAMutation:
		return mutationOwners(ctx, m, "security", func(c *ent.Client, ids []string) ([]string, error) {
			return c.AccountMFA.Query().Where(accountmfa.IDIn(ids...)).Select(accountmfa.FieldAccountID).Strings(ctx)
		})
	case *ent.OIDCIdentityMutation:
		return mutationOwners(ctx, m, "security", func(c *ent.Client, ids []int64) ([]string, error) {
			return c.OIDCIdentity.Query().Where(oidcidentity.IDIn(ids...)).Select(oidcidentity.FieldAccountID).Strings(ctx)
		})
	case *ent.PasskeyMutation:
		return mutationOwners(ctx, m, "security", func(c *ent.Client, ids []string) ([]string, error) {
			return c.Passkey.Query().Where(passkey.IDIn(ids...)).Select(passkey.FieldAccountID).Strings(ctx)
		})
	case *ent.ContainerStateMutation:
		return "containers", []string{""}, nil
	case *ent.ManagedModelMutation, *ent.ModelChannelMutation, *ent.ModelPriceMutation, *ent.ToolChannelMutation:
		return "models", []string{""}, nil
	case *ent.RuntimeSettingMutation:
		return "config", []string{""}, nil
	case *ent.BillingCatalogMutation, *ent.PaymentApplicationMutation:
		return "billing", []string{""}, nil
	case *ent.RunMutation:
		// Automation history follows the assigned Clara run after dispatch.
		_, state := m.State()
		_, finished := m.FinishedAt()
		if !m.Op().Is(ent.OpUpdate|ent.OpUpdateOne) || (!state && !finished) {
			return "", nil, nil
		}
		return mutationOwners(ctx, m, "automation-runs", func(c *ent.Client, ids []string) ([]string, error) {
			return c.ResidentAgent.Query().Where(residentagent.HasResidentEventsWith(
				residentevent.RunIDIn(ids...), residentevent.KindIn("automation", "inbox"))).Select(residentagent.FieldAccountID).Strings(ctx)
		})
	case *ent.ResidentEventMutation:
		if _, assigned := m.RunID(); !assigned || !m.Op().Is(ent.OpUpdate|ent.OpUpdateOne) {
			return "", nil, nil
		}
		return mutationOwners(ctx, m, "automation-runs", func(c *ent.Client, ids []int64) ([]string, error) {
			return c.ResidentAgent.Query().Where(residentagent.HasResidentEventsWith(
				residentevent.IDIn(ids...), residentevent.KindIn("automation", "inbox"))).Select(residentagent.FieldAccountID).Strings(ctx)
		})
	case *ent.AutomationMessageMutation:
		if id, ok := m.AutomationID(); ok {
			ids, err := m.Client().Automation.Query().Where(automation.IDEQ(id)).Select(automation.FieldAccountID).Strings(ctx)
			return "automation-inbox", ids, err
		}
		return mutationOwners(ctx, m, "automation-inbox", func(c *ent.Client, ids []int64) ([]string, error) {
			return c.Automation.Query().Where(automation.HasAutomationMessagesWith(automationmessage.IDIn(ids...))).Select(automation.FieldAccountID).Strings(ctx)
		})
	case *ent.AgentTickRunMutation:
		if id, ok := m.AgentID(); ok {
			return tickOwner(ctx, m.Client(), id)
		}
		return mutationOwners(ctx, m, "activity", func(c *ent.Client, ids []int64) ([]string, error) {
			return c.ResidentAgent.Query().Where(residentagent.HasTickRunsWith(agenttickrun.IDIn(ids...))).Select(residentagent.FieldAccountID).Strings(ctx)
		})
	case *ent.AgentTickSubscriptionMutation:
		if id, ok := m.AgentID(); ok {
			return tickOwner(ctx, m.Client(), id)
		}
		return mutationOwners(ctx, m, "activity", func(c *ent.Client, ids []string) ([]string, error) {
			return c.ResidentAgent.Query().Where(residentagent.HasTickSubscriptionsWith(agentticksubscription.IDIn(ids...))).Select(residentagent.FieldAccountID).Strings(ctx)
		})
	case *ent.AccountPreferenceMutation:
		return mutationOwners(ctx, m, "preferences", func(c *ent.Client, ids []int64) ([]string, error) {
			return c.AccountPreference.Query().Where(accountpreference.IDIn(ids...)).Select(accountpreference.FieldAccountID).Strings(ctx)
		})
	case *ent.AutomationMutation:
		return mutationOwners(ctx, m, "automations", func(c *ent.Client, ids []string) ([]string, error) {
			return c.Automation.Query().Where(automation.IDIn(ids...)).Select(automation.FieldAccountID).Strings(ctx)
		})
	case *ent.AutomationRunMutation:
		return mutationOwners(ctx, m, "automation-runs", func(c *ent.Client, ids []string) ([]string, error) {
			return c.AutomationRun.Query().Where(automationrun.IDIn(ids...)).Select(automationrun.FieldAccountID).Strings(ctx)
		})
	case *ent.ResidentAgentMutation:
		return mutationOwners(ctx, m, "activity", func(c *ent.Client, ids []int64) ([]string, error) {
			return c.ResidentAgent.Query().Where(residentagent.IDIn(ids...)).Select(residentagent.FieldAccountID).Strings(ctx)
		})
	case *ent.ArchiveJobMutation:
		return mutationOwners(ctx, m, "archives", func(c *ent.Client, ids []string) ([]string, error) {
			return c.ArchiveJob.Query().Where(archivejob.IDIn(ids...)).Select(archivejob.FieldAccountID).Strings(ctx)
		})
	case *ent.LibraryBookmarkMutation:
		return mutationOwners(ctx, m, "library", func(c *ent.Client, ids []int) ([]string, error) {
			return c.LibraryBookmark.Query().Where(librarybookmark.IDIn(ids...)).Select(librarybookmark.FieldAccountID).Strings(ctx)
		})
	case *ent.SSHKeyMutation:
		return mutationOwners(ctx, m, "devices", func(c *ent.Client, ids []string) ([]string, error) {
			return c.SSHKey.Query().Where(sshkey.IDIn(ids...)).Select(sshkey.FieldAccountID).Strings(ctx)
		})
	case *ent.DeviceMutation:
		return mutationOwners(ctx, m, "devices", func(c *ent.Client, ids []int64) ([]string, error) {
			return c.Device.Query().Where(device.IDIn(ids...)).Select(device.FieldAccountID).Strings(ctx)
		})
	case *ent.DesktopDeviceMutation:
		return mutationOwners(ctx, m, "devices", func(c *ent.Client, ids []int64) ([]string, error) {
			return c.DesktopDevice.Query().Where(desktopdevice.IDIn(ids...)).Select(desktopdevice.FieldAccountID).Strings(ctx)
		})
	case *ent.HostedTerminalMutation:
		return mutationOwners(ctx, m, "terminals", func(c *ent.Client, ids []string) ([]string, error) {
			return c.HostedTerminal.Query().Where(hostedterminal.IDIn(ids...)).Select(hostedterminal.FieldAccountID).Strings(ctx)
		})
	case *ent.ChannelPairingMutation:
		return mutationOwners(ctx, m, "pairing", func(c *ent.Client, ids []string) ([]string, error) {
			return c.ChannelPairing.Query().Where(channelpairing.IDIn(ids...)).Select(channelpairing.FieldAccountID).Strings(ctx)
		})
	case *ent.ChannelBindingMutation:
		// The upstream receive cursor is private to the connector.
		if fields := m.Fields(); m.Op().Is(ent.OpUpdate|ent.OpUpdateOne) && len(fields) == 1 && fields[0] == channelbinding.FieldCursor && len(m.ClearedFields()) == 0 {
			return "", nil, nil
		}
		return mutationOwners(ctx, m, "channels", func(c *ent.Client, ids []string) ([]string, error) {
			return c.ChannelBinding.Query().Where(channelbinding.IDIn(ids...)).Select(channelbinding.FieldAccountID).Strings(ctx)
		})
	case *ent.BillingOrderMutation:
		return mutationOwners(ctx, m, "billing", func(c *ent.Client, ids []int64) ([]string, error) {
			return c.BillingOrder.Query().Where(billingorder.IDIn(ids...)).Select(billingorder.FieldAccountID).Strings(ctx)
		})
	case *ent.BillingPreferenceMutation:
		return mutationOwners(ctx, m, "billing", func(c *ent.Client, ids []int64) ([]string, error) {
			return c.BillingPreference.Query().Where(billingpreference.IDIn(ids...)).Select(billingpreference.FieldAccountID).Strings(ctx)
		})
	case *ent.BillingSubscriptionMutation:
		return mutationOwners(ctx, m, "billing", func(c *ent.Client, ids []int64) ([]string, error) {
			return c.BillingSubscription.Query().Where(billingsubscription.IDIn(ids...)).Select(billingsubscription.FieldAccountID).Strings(ctx)
		})
	case *ent.BillingChargeMutation:
		return mutationOwners(ctx, m, "billing", func(c *ent.Client, ids []int64) ([]string, error) {
			return c.BillingCharge.Query().Where(billingcharge.IDIn(ids...)).Select(billingcharge.FieldAccountID).Strings(ctx)
		})
	case *ent.BillingAdjustmentMutation:
		return mutationOwners(ctx, m, "billing", func(c *ent.Client, ids []int64) ([]string, error) {
			return c.BillingAdjustment.Query().Where(billingadjustment.IDIn(ids...)).Select(billingadjustment.FieldAccountID).Strings(ctx)
		})
	}
	return "", nil, nil
}

func tickOwner(ctx context.Context, c *ent.Client, id int64) (string, []string, error) {
	accounts, err := c.ResidentAgent.Query().Where(residentagent.IDEQ(id)).Select(residentagent.FieldAccountID).Strings(ctx)
	return "activity", accounts, err
}
