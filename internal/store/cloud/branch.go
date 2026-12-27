package cloud

import (
	"cmp"
	"context"
	"maps"
	"regexp"
	"slices"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/message"
	"clara/ent/cloud/predicate"
	"clara/ent/cloud/submission"
	"clara/pkg/util/id"

	entsql "entgo.io/ent/dialect/sql"
)

func BranchMessageKey(branch, original string) string {
	return id.Derive("msg", "branch", branch+"\x00"+original)
}

func WithoutUndeliveredSubmission() predicate.Message {
	return func(selector *entsql.Selector) {
		item := entsql.Table(submission.Table)
		invisible := entsql.Dialect(selector.Dialect()).Select(item.C(submission.FieldID)).From(item).
			Where(entsql.And(entsql.Or(entsql.ColumnsEQ(item.C(submission.FieldKey), selector.C(message.FieldKey)),
				entsql.ColumnsEQ(item.C(submission.FieldKey), selector.C(message.FieldSendKey))),
				entsql.NEQ(item.C(submission.FieldStatus), submission.StatusDelivered)))
		selector.Where(entsql.NotExists(invisible))
	}
}

const branchMigrationBatch = 100

func (s *Store) backfillBranchGroups(ctx context.Context) error {
	var after string
	for {
		branches, err := s.Conversation.Query().Where(conversation.KindEQ(conversation.KindOrdinary),
			conversation.BranchAfterMessageSequenceGT(0), conversation.IDGT(after),
			conversation.HasMessagesWith(message.TurnIDEQ(""), message.DisplayGroupIDIsNil(),
				message.RoleIn("user", "channel", "clara", "assistant"), WithoutUndeliveredSubmission(), func(q *entsql.Selector) {
					parent := entsql.Dialect(q.Dialect()).Table(conversation.Table)
					q.Where(entsql.ColumnsLTE(q.C(message.FieldID), parent.C(conversation.FieldBranchAfterMessageSequence)))
				})).
			Order(conversation.ByID()).Limit(branchMigrationBatch).
			Select(conversation.FieldID, conversation.FieldAccountID, conversation.FieldBranchSourceID, conversation.FieldBranchAfterMessageSequence).All(ctx)
		if err != nil {
			return err
		}
		for _, branch := range branches {
			if err := s.Write(ctx, func(tx *ent.Tx) error {
				return backfillBranch(ctx, tx, branch)
			}); err != nil {
				return err
			}
			after = branch.ID
		}
		if len(branches) < branchMigrationBatch {
			return nil
		}
	}
}

// An inherited prefix is immutable. Commit each conversation atomically so an
// interrupted upgrade cannot split a group at a page boundary on restart.
func backfillBranch(ctx context.Context, tx *ent.Tx, branch *ent.Conversation) error {
	query := tx.Message.Query().Where(message.ConversationIDEQ(branch.ID), message.IDLTE(branch.BranchAfterMessageSequence),
		message.RoleIn("user", "channel", "clara", "assistant"), WithoutUndeliveredSubmission()).
		Order(message.ByID()).Limit(branchMigrationBatch).Select(message.FieldID, message.FieldKey, message.FieldSendKey,
		message.FieldRole, message.FieldBody, message.FieldAttachment, message.FieldTurnID, message.FieldDisplayGroupID)
	var after int64
	var group, send string
	var replied bool
	var ancestors []string
	for {
		rows, err := query.Clone().Where(message.IDGT(after)).All(ctx)
		if err != nil {
			return err
		}
		groups := make(map[int64]string)
		links := make(map[string]bool)
		for _, row := range rows {
			after = row.ID
			if row.TurnID != "" || row.DisplayGroupID != "" {
				group = ""
				continue
			}
			assistant := row.Role == "assistant"
			file := assistant && len(row.Attachment) != 0
			sameSend := row.SendKey != "" && row.SendKey == send
			if group == "" || !sameSend && (!assistant || replied && !file) {
				group, replied = row.Key, false
			}
			send = cmp.Or(row.SendKey, row.Key)
			groups[row.ID] = group
			if assistant && !file {
				replied = true
				for _, match := range branchLinks.FindAllStringSubmatch(row.Body, -1) {
					links[match[1]] = true
				}
			}
		}
		if err := writeBranchGroups(ctx, tx, groups); err != nil {
			return err
		}
		if len(links) > 0 && ancestors == nil {
			ancestors, err = branchAncestors(ctx, tx, branch)
			if err != nil {
				return err
			}
		}
		for link := range links {
			for keys := range slices.Chunk(inheritedFileKeys(ancestors, link), branchMigrationBatch) {
				if err := tx.Message.Update().Where(message.ConversationIDEQ(branch.ID), message.IDLTE(branch.BranchAfterMessageSequence),
					message.RoleEQ("assistant"), message.TurnIDEQ(""), message.AttachmentNotNil(), message.AttachmentLinkIDIsNil(),
					message.KeyIn(keys...)).SetAttachmentLinkID(link).Exec(ctx); err != nil {
					return err
				}
			}
		}
		if len(rows) < branchMigrationBatch {
			return nil
		}
	}
}

func writeBranchGroups(ctx context.Context, tx *ent.Tx, groups map[int64]string) error {
	if len(groups) == 0 {
		return nil
	}
	ids := slices.Collect(maps.Keys(groups))
	return tx.Message.Update().Where(message.IDIn(ids...)).Modify(func(update *entsql.UpdateBuilder) {
		update.Set(message.FieldDisplayGroupID, entsql.ExprFunc(func(b *entsql.Builder) {
			b.WriteString("CASE ").Ident(message.FieldID)
			for id, group := range groups {
				b.WriteString(" WHEN ").Arg(id).WriteString(" THEN ").Arg(group)
			}
			b.WriteString(" END")
		}))
	}).Exec(ctx)
}

var branchLinks = regexp.MustCompile(`attachment:([^\s)>]+)`)

func branchAncestors(ctx context.Context, tx *ent.Tx, branch *ent.Conversation) ([]string, error) {
	chain := []string{branch.ID}
	for source := branch.BranchSourceID; source != "" && !slices.Contains(chain, source); {
		chain = append(chain, source)
		parent, err := tx.Conversation.Query().Where(conversation.IDEQ(source), conversation.AccountIDEQ(branch.AccountID)).
			Select(conversation.FieldBranchSourceID).Only(ctx)
		if ent.IsNotFound(err) {
			break
		}
		if err != nil {
			return nil, err
		}
		source = parent.BranchSourceID
	}
	return chain, nil
}

// A branch made before the switch to derived keys can itself be branched
// afterwards. Check each possible transition against the exact stored key.
func inheritedFileKeys(chain []string, link string) []string {
	var keys []string
	for depth := range chain {
		prefixed := link
		for split := depth; split >= 0; split-- {
			key := prefixed
			for i := split; i >= 0; i-- {
				key = BranchMessageKey(chain[i], key)
			}
			keys = append(keys, key)
			prefixed = chain[split] + ":" + prefixed
		}
		keys = append(keys, prefixed)
	}
	return keys
}
