package sharing

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io/fs"
	"strconv"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/file"
	"clara/ent/cloud/sharelink"
	"clara/ent/cloud/sharelinkclaim"
	"clara/ent/cloud/sharelinkremoval"
	"clara/internal/secret"
	"clara/internal/selected/sharing/contract"
	store "clara/internal/store/cloud"
)

type target = contract.Target
type Resources struct {
	ValidID func(string) bool
	Active  func(context.Context, *ent.Client, string) error
	Write   func(context.Context, string, bool, func(*ent.Tx) error) error
	Changed func(context.Context, *ent.Tx, int64, string, string) error
}
type Service struct {
	db        *store.Store
	resources Resources
	targets   map[string]target
}

func New(db *store.Store, r Resources) *Service {
	return &Service{db: db, resources: r, targets: targets}
}
func (s *Service) targetKey(node *ent.File) string {
	key := "storage"
	if node.Namespace != "" {
		key = "scope." + node.Namespace
	} else if _, ok := s.targets["media."+node.MediaClass]; ok {
		key = "media." + node.MediaClass
	}
	return key
}
func (s *Service) target(node *ent.File) (target, bool) {
	t, ok := s.targets[s.targetKey(node)]
	return t, ok
}

const (
	ShareLinkActive        = "active"
	ShareLinkInvalid       = "invalid"
	ShareLinkExpired       = "expired"
	ShareLinkRevoked       = "revoked"
	ShareLinkExhausted     = "exhausted"
	ShareLinkMemberRemoved = "member_removed"
	ShareLinkOwner         = "owner"
	ShareLinkAlreadyJoined = "already_joined"
	ShareLinkRoleChanged   = "role_changed"
)

type ShareTarget struct{ EntryID, Field, ID string }

type ShareLinkOptions struct {
	Role                   string
	MaxAccounts, ExpiresAt int64
}

type ShareLink struct {
	ID, Token, Role, Status              string
	MaxAccounts, ExpiresAt, UsedAccounts int64
}

type ShareLinkPreview struct {
	Status, Name, Kind, OwnerName, Role, EntryID string
	Field, ID                                    string
	destination                                  string
}

func grantRole(role string) bool { return role == "viewer" || role == "editor" }

func validShareLinkOptions(options ShareLinkOptions, now int64) bool {
	return grantRole(options.Role) && options.MaxAccounts >= 0 && (options.ExpiresAt == 0 || options.ExpiresAt > now)
}

func linkStatus(link *ent.ShareLink, now int64) string {
	switch {
	case link.Revoked:
		return ShareLinkRevoked
	case link.ExpiresAt > 0 && link.ExpiresAt <= now:
		return ShareLinkExpired
	case link.MaxAccounts > 0 && link.UsedAccounts >= link.MaxAccounts:
		return ShareLinkExhausted
	default:
		return ShareLinkActive
	}
}

func shareLinkView(link *ent.ShareLink, box *secret.Box, now int64) (ShareLink, error) {
	view := ShareLink{ID: strconv.FormatInt(link.ID, 10), Role: link.Role, Status: linkStatus(link, now),
		MaxAccounts: link.MaxAccounts, ExpiresAt: link.ExpiresAt, UsedAccounts: link.UsedAccounts}
	if view.Status == ShareLinkActive {
		token, err := box.OpenText(shareLinkTokenScope(link.TokenHash), link.TokenCiphertext)
		if err != nil {
			return ShareLink{}, err
		}
		view.Token = token
	}
	return view, nil
}

func shareLinkTokenScope(hash string) string { return "share.link:" + hash }

func shareLinkTokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func validShareLinkToken(token string) bool {
	if len(token) != base64.RawURLEncoding.EncodedLen(32) {
		return false
	}
	_, err := base64.RawURLEncoding.Strict().DecodeString(token)
	return err == nil
}

func (s *Service) ownedLinkResource(ctx context.Context, client *ent.Client, actor string, target ShareTarget) (*ent.File, error) {
	if target.Field != "" {
		if target.EntryID != "" || target.ID == "" {
			return nil, fs.ErrInvalid
		}
		if err := s.resources.Active(ctx, client, actor); err != nil {
			return nil, err
		}
		var key string
		for k, t := range s.targets {
			if t.IDField == target.Field {
				if key != "" {
					return nil, fs.ErrInvalid
				}
				key = k
			}
		}
		t := s.targets[key]
		if key == "" || t.Resolve == nil || t.Describe == nil {
			return nil, fs.ErrInvalid
		}
		node, err := t.Resolve(ctx, client, actor, target.ID)
		if err != nil {
			return nil, err
		}
		if node == nil || node.AccountID != actor || key != s.targetKey(node) {
			return nil, fs.ErrPermission
		}
		_, _, id, err := t.Describe(ctx, client, node)
		if err != nil {
			return nil, err
		}
		if id != target.ID {
			return nil, fs.ErrPermission
		}
		return node, nil
	}
	if target.ID != "" || !s.resources.ValidID(target.EntryID) {
		return nil, fs.ErrInvalid
	}
	if err := s.resources.Active(ctx, client, actor); err != nil {
		return nil, err
	}
	node, err := client.File.Query().Where(file.PublicIDEQ(target.EntryID), file.AccountIDEQ(actor)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, fs.ErrNotExist
	}
	if err != nil {
		return nil, err
	}
	t, ok := s.target(node)
	if !ok {
		return nil, fs.ErrPermission
	}
	if t.IDField != "" || t.Summary == nil {
		return nil, fs.ErrPermission
	}
	if _, _, ok = t.Summary(node); !ok {
		return nil, fs.ErrPermission
	}
	return node, nil
}

func (s *Service) CreateShareLink(ctx context.Context, actor string, target ShareTarget, options ShareLinkOptions, box *secret.Box) (ShareLink, error) {
	var result ShareLink
	err := s.resources.Write(ctx, actor, true, func(tx *ent.Tx) error {
		now := time.Now().UnixMilli()
		if !validShareLinkOptions(options, now) {
			return fs.ErrInvalid
		}
		node, err := s.ownedLinkResource(ctx, tx.Client(), actor, target)
		if err != nil {
			return err
		}
		var raw [32]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return err
		}
		token := base64.RawURLEncoding.EncodeToString(raw[:])
		hash := shareLinkTokenHash(token)
		ciphertext, err := box.SealText(shareLinkTokenScope(hash), token)
		if err != nil {
			return err
		}
		link, err := tx.ShareLink.Create().SetNodeID(node.ID).SetOwnerID(actor).SetTokenHash(hash).SetTokenCiphertext(ciphertext).
			SetRole(options.Role).SetExpiresAt(options.ExpiresAt).SetMaxAccounts(options.MaxAccounts).Save(ctx)
		if err != nil {
			return err
		}
		result = ShareLink{ID: strconv.FormatInt(link.ID, 10), Token: token, Role: link.Role, Status: ShareLinkActive,
			MaxAccounts: link.MaxAccounts, ExpiresAt: link.ExpiresAt}
		return nil
	})
	return result, err
}

func (s *Service) ListShareLinks(ctx context.Context, actor string, target ShareTarget, box *secret.Box) ([]ShareLink, error) {
	var result []ShareLink
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		node, err := s.ownedLinkResource(ctx, tx.Client(), actor, target)
		if err != nil {
			return err
		}
		rows, err := tx.ShareLink.Query().Where(sharelink.NodeIDEQ(node.ID), sharelink.OwnerIDEQ(actor)).Order(ent.Desc(sharelink.FieldID)).All(ctx)
		if err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		result = make([]ShareLink, 0, len(rows))
		for _, link := range rows {
			view, err := shareLinkView(link, box, now)
			if err != nil {
				return err
			}
			result = append(result, view)
		}
		return nil
	})
	return result, err
}

func (s *Service) editShareLink(ctx context.Context, actor string, target ShareTarget, rawID string, edit func(*ent.Tx, *ent.ShareLink) error) error {
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != rawID {
		return fs.ErrInvalid
	}
	return s.resources.Write(ctx, actor, true, func(tx *ent.Tx) error {
		node, err := s.ownedLinkResource(ctx, tx.Client(), actor, target)
		if err != nil {
			return err
		}
		link, err := tx.ShareLink.Query().Where(sharelink.IDEQ(id), sharelink.NodeIDEQ(node.ID), sharelink.OwnerIDEQ(actor)).Only(ctx)
		if err != nil {
			if ent.IsNotFound(err) {
				return fs.ErrNotExist
			}
			return err
		}
		return edit(tx, link)
	})
}

func (s *Service) UpdateShareLink(ctx context.Context, actor string, target ShareTarget, id string, options ShareLinkOptions, box *secret.Box) (ShareLink, error) {
	var result ShareLink
	err := s.editShareLink(ctx, actor, target, id, func(tx *ent.Tx, link *ent.ShareLink) error {
		now := time.Now().UnixMilli()
		if !validShareLinkOptions(options, now) {
			return fs.ErrInvalid
		}
		if link.Revoked {
			return fs.ErrPermission
		}
		link, err := tx.ShareLink.UpdateOneID(link.ID).SetRole(options.Role).SetExpiresAt(options.ExpiresAt).SetMaxAccounts(options.MaxAccounts).Save(ctx)
		if err != nil {
			return err
		}
		result, err = shareLinkView(link, box, now)
		return err
	})
	return result, err
}

func (s *Service) RevokeShareLink(ctx context.Context, actor string, target ShareTarget, id string) error {
	return s.editShareLink(ctx, actor, target, id, func(tx *ent.Tx, link *ent.ShareLink) error {
		return tx.ShareLink.UpdateOneID(link.ID).SetRevoked(true).Exec(ctx)
	})
}

func (s *Service) linkedResource(ctx context.Context, client *ent.Client, link *ent.ShareLink) (*ent.File, ShareLinkPreview, error) {
	preview := ShareLinkPreview{Status: ShareLinkInvalid}
	if link.Edges.Owner.Disabled {
		return nil, preview, nil
	}
	node, err := client.File.Query().Where(file.IDEQ(link.NodeID), file.AccountIDEQ(link.OwnerID)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, preview, nil
	}
	if err != nil {
		return nil, preview, err
	}
	t, ok := s.target(node)
	if !ok {
		return nil, preview, nil
	}
	if t.IDField != "" {
		if t.Describe == nil {
			return nil, preview, nil
		}
		name, kind, id, err := t.Describe(ctx, client, node)
		if ent.IsNotFound(err) || errors.Is(err, fs.ErrNotExist) {
			return nil, preview, nil
		}
		if err != nil {
			return nil, preview, err
		}
		if id == "" {
			return nil, preview, nil
		}
		preview.Name, preview.Kind, preview.Field, preview.destination = name, kind, t.IDField, id
	} else {
		name, kind, ok := t.Summary(node)
		if !ok {
			return nil, preview, nil
		}
		preview.Name, preview.Kind = name, kind
	}
	preview.OwnerName = link.Edges.Owner.DisplayName
	preview.Role = link.Role
	return node, preview, nil
}

func openLinkedResource(preview *ShareLinkPreview, node *ent.File, status, role string) {
	preview.Status, preview.Role = status, role
	if preview.Field != "" {
		preview.ID = preview.destination
	} else {
		preview.EntryID = node.PublicID
	}
}

func (s *Service) inspectShareLink(ctx context.Context, client *ent.Client, actor string, link *ent.ShareLink, now int64) (*ent.File, ShareLinkPreview, bool, error) {
	node, preview, err := s.linkedResource(ctx, client, link)
	if err != nil || node == nil {
		return node, preview, false, err
	}
	status := linkStatus(link, now)
	if actor == "" {
		if status != ShareLinkActive {
			preview = ShareLinkPreview{}
		}
		preview.Status = status
		return node, preview, false, nil
	}
	if actor == link.OwnerID {
		openLinkedResource(&preview, node, ShareLinkOwner, "owner")
		return node, preview, false, nil
	}
	t, _ := s.target(node)
	role, err := t.Access(ctx, client, node, actor)
	if err != nil {
		return nil, preview, false, err
	}
	if role != "" {
		openLinkedResource(&preview, node, ShareLinkAlreadyJoined, role)
		return node, preview, false, nil
	}
	if status == ShareLinkRevoked || status == ShareLinkExpired {
		return node, ShareLinkPreview{Status: status}, false, nil
	}
	removal, err := client.ShareLinkRemoval.Query().Where(sharelinkremoval.NodeIDEQ(link.NodeID), sharelinkremoval.AccountIDEQ(actor)).Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return nil, preview, false, err
	}
	if removal != nil && removal.ThroughLinkID >= link.ID {
		return node, ShareLinkPreview{Status: ShareLinkMemberRemoved}, false, nil
	}
	claimed, err := client.ShareLinkClaim.Query().Where(sharelinkclaim.LinkIDEQ(link.ID), sharelinkclaim.AccountIDEQ(actor)).Exist(ctx)
	if err != nil {
		return nil, preview, false, err
	}
	if status == ShareLinkExhausted && !claimed {
		return node, ShareLinkPreview{Status: status}, false, nil
	}
	preview.Status = ShareLinkActive
	return node, preview, claimed, nil
}

func (s *Service) PreviewShareLink(ctx context.Context, actor, token string) (ShareLinkPreview, error) {
	preview := ShareLinkPreview{Status: ShareLinkInvalid}
	if !validShareLinkToken(token) {
		return preview, nil
	}
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		if actor != "" {
			if err := s.resources.Active(ctx, tx.Client(), actor); err != nil {
				return err
			}
		}
		link, err := tx.ShareLink.Query().Where(sharelink.TokenHashEQ(shareLinkTokenHash(token))).WithOwner().Only(ctx)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		_, preview, _, err = s.inspectShareLink(ctx, tx.Client(), actor, link, time.Now().UnixMilli())
		return err
	})
	return preview, err
}

func (s *Service) AcceptShareLink(ctx context.Context, actor, token, confirmedRole string) (ShareLinkPreview, error) {
	preview := ShareLinkPreview{Status: ShareLinkInvalid}
	if actor == "" || !grantRole(confirmedRole) {
		return preview, fs.ErrInvalid
	}
	if !validShareLinkToken(token) {
		return preview, nil
	}
	hash := shareLinkTokenHash(token)
	owner, err := s.db.ShareLink.Query().Where(sharelink.TokenHashEQ(hash)).Select(sharelink.FieldOwnerID).String(ctx)
	if ent.IsNotFound(err) {
		return preview, nil
	}
	if err != nil {
		return preview, err
	}
	err = s.resources.Write(ctx, owner, true, func(tx *ent.Tx) error {
		if err := s.resources.Active(ctx, tx.Client(), actor); err != nil {
			return err
		}
		link, err := tx.ShareLink.Query().Where(sharelink.TokenHashEQ(hash), sharelink.OwnerIDEQ(owner)).WithOwner().Only(ctx)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		node, view, claimed, err := s.inspectShareLink(ctx, tx.Client(), actor, link, now)
		preview = view
		if err != nil || preview.Status != ShareLinkActive {
			return err
		}
		if confirmedRole != link.Role {
			preview.Status = ShareLinkRoleChanged
			return nil
		}
		if err := s.joinLinkedResource(ctx, tx, actor, link, node, now, claimed); err != nil {
			return err
		}
		openLinkedResource(&preview, node, ShareLinkAlreadyJoined, link.Role)
		return nil
	})
	return preview, err
}

func (s *Service) joinLinkedResource(ctx context.Context, tx *ent.Tx, actor string, link *ent.ShareLink, node *ent.File, now int64, claimed bool) error {
	if !claimed {
		if err := tx.ShareLinkClaim.Create().SetLinkID(link.ID).SetAccountID(actor).Exec(ctx); err != nil {
			return err
		}
		if err := tx.ShareLink.UpdateOneID(link.ID).AddUsedAccounts(1).Exec(ctx); err != nil {
			return err
		}
	}
	t, _ := s.target(node)
	if err := t.Grant(ctx, tx, node, actor, link.Role, now); err != nil {
		return err
	}
	if t.Changed != nil {
		return t.Changed(ctx, tx, node, actor)
	}
	if t.IDField != "" {
		return nil
	}
	return s.resources.Changed(ctx, tx, node.ID, node.PublicID, actor)
}

// BlockRemovedShareMember requires the resource owner's write lock.
func BlockRemovedShareMember(ctx context.Context, tx *ent.Tx, nodeID int64, owner, recipient string) error {
	through, err := tx.ShareLink.Query().Where(sharelink.NodeIDEQ(nodeID), sharelink.OwnerIDEQ(owner)).Order(ent.Desc(sharelink.FieldID)).FirstID(ctx)
	if ent.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return tx.ShareLinkRemoval.Create().SetNodeID(nodeID).SetAccountID(recipient).SetThroughLinkID(through).
		OnConflictColumns(sharelinkremoval.FieldNodeID, sharelinkremoval.FieldAccountID).UpdateThroughLinkID().Exec(ctx)
}
