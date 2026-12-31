package endpoint

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"

	ent "clara/ent/cloud"
	"clara/internal/apperror"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/secret"
	auth "clara/internal/selected/account/cloud"
	"clara/internal/selected/account/cloud/authzen"
	"clara/internal/selected/account/cloud/profiles"
	automations "clara/internal/selected/automation/cloud"
	billing "clara/internal/selected/billing/cloud"
	channel "clara/internal/selected/channels/cloud"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/services"
	container "clara/internal/selected/containers/cloud"
	device "clara/internal/selected/devices/cloud"
	knowledge "clara/internal/selected/knowledge/cloud"
	relay "clara/internal/selected/models/cloud"
	blob "clara/internal/selected/storage/cloud"
	"connectrpc.com/connect"
)

// Context supplies shared services to the handlers of the original CloudService.
type Context struct {
	Containers   *container.Service `do:""`
	Billing      *billing.Service   `do:""`
	Relay        *relay.Service
	OIDC         *auth.OIDC         `do:""`
	Passkeys     *auth.Passkeys     `do:""`
	EmailChanges *auth.EmailChanges `do:""`
	Channels     *channel.Service   `do:""`
	Agents       *services.Services `do:""`
	Auth         auth.Service       `do:""`
	Blobs        *blob.Store        `do:""`
	Devices      *device.Service    `do:""`
	Knowledge    *knowledge.Service `do:""`
	Log          *slog.Logger       `do:""`
}

func (s *Context) Account(ctx context.Context, header http.Header) (profiles.AccountProfile, error) {
	account, err := s.Auth.AuthenticateSession(ctx, header.Get("Authorization"))
	return account, s.RPCError(ctx, err)
}

func AccountRPC[T any](ctx context.Context, s *Context, header http.Header, run func(string) (*T, error)) (*connect.Response[T], error) {
	account, err := s.Account(ctx, header)
	if err != nil {
		return nil, err
	}
	msg, err := run(account.ID)
	return Response(msg, s.RPCError(ctx, err))
}

func AccountAction[T any](ctx context.Context, s *Context, header http.Header, run func(string) error) (*connect.Response[T], error) {
	return AccountRPC(ctx, s, header, func(id string) (*T, error) {
		return new(T), run(id)
	})
}

func (s *Context) LiveAccount(ctx context.Context, header interface{ Get(string) string }) (*ent.Account, error) {
	account, err := s.Auth.Authenticate(ctx, header.Get("Authorization"))
	return account, s.RPCError(ctx, err)
}

func (s *Context) RPCError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if detail, ok := apperror.Details(err); ok {
		switch detail.Reason {
		case device.DesktopNotDispatched, device.DesktopOutcomeUnknown, device.DesktopReadIncomplete, device.DesktopOutputIncomplete, "device_offline":
			return ConnectError(connect.CodeUnavailable, err)
		case device.DesktopSessionChanged, device.DesktopPaused:
			return ConnectError(connect.CodeFailedPrecondition, err)
		}
	}
	var code connect.Code
	switch {
	case errors.Is(err, auth.ErrCredentials):
		code = connect.CodeUnauthenticated
	case errors.Is(err, host.ErrPersonalAgent), errors.Is(err, auth.ErrRegistration), errors.Is(err, auth.ErrDelegatedSession), errors.Is(err, secret.ErrUnavailable):
		code = connect.CodePermissionDenied
	case errors.Is(err, authzen.ErrDenied), errors.Is(err, auth.ErrNostrDisabled), errors.Is(err, relay.ErrCodexLoginDenied):
		code = connect.CodePermissionDenied
	case errors.Is(err, auth.ErrEmailInUse), errors.Is(err, auth.ErrPasskeyExists), errors.Is(err, fs.ErrExist), errors.Is(err, automations.ErrAutomationInboxConflict),
		errors.Is(err, device.ErrAliasExists):
		code = connect.CodeAlreadyExists
	case ent.IsNotFound(err), errors.Is(err, fs.ErrNotExist):
		code = connect.CodeNotFound
	case errors.Is(err, host.ErrInvalid), errors.Is(err, auth.ErrDisplayName), errors.Is(err, relay.ErrRoute), errors.Is(err, relay.ErrPrice), errors.Is(err, relay.ErrModel), errors.Is(err, relay.ErrCodexCallbackInvalid), errors.Is(err, device.ErrInvalid), errors.Is(err, host.ErrNotOrdinary), errors.Is(err, fs.ErrInvalid),
		errors.Is(err, auth.ErrSecurityPassword), errors.Is(err, auth.ErrPasskeyName), errors.Is(err, auth.ErrPasskeyResponse),
		errors.Is(err, auth.ErrMFACode),
		errors.Is(err, auth.ErrEmailChangeCode), errors.Is(err, auth.ErrEmailChangeAddress), errors.Is(err, auth.ErrOIDCOrigin):
		code = connect.CodeInvalidArgument
	case errors.Is(err, chats.ErrQueueChanged), errors.Is(err, knowledge.ErrConflict), errors.Is(err, device.ErrDeviceChanged):
		code = connect.CodeAborted
	case errors.Is(err, blob.ErrDirectoryNotEmpty), errors.Is(err, blob.ErrProjectFolderRequired), errors.Is(err, blob.ErrProjectFolderInUse),
		errors.Is(err, chats.ErrQueuePaused), errors.Is(err, host.ErrLocked), errors.Is(err, host.ErrContextChanged),
		errors.Is(err, chats.ErrTemporaryConversation), errors.Is(err, automations.ErrAutomationPaused),
		errors.Is(err, device.ErrKeyInUse), errors.Is(err, device.ErrDeviceInUse), errors.Is(err, device.ErrSSHDisabled),
		errors.Is(err, device.ErrKeyRequired), errors.Is(err, device.ErrJumpUnavailable),
		errors.Is(err, automations.ErrAutomationRunRequiresCron), errors.Is(err, automations.ErrAutomationInboxTokenUnreadable),
		errors.Is(err, auth.ErrUnsettledPayments), errors.Is(err, channel.ErrBotNotConfigured),
		errors.Is(err, auth.ErrSecurityVerification), errors.Is(err, auth.ErrPasswordEmailRequired), errors.Is(err, auth.ErrLastLoginMethod), errors.Is(err, auth.ErrPasskeysUnavailable),
		errors.Is(err, auth.ErrMFAChallenge), errors.Is(err, auth.ErrMFAReauthRequired), errors.Is(err, auth.ErrAuthenticatorEnabled), errors.Is(err, auth.ErrAuthenticatorMissing),
		errors.Is(err, auth.ErrPasskeyChallenge), errors.Is(err, auth.ErrEmailChangeUnavailable), errors.Is(err, auth.ErrOIDCProvider):
		code = connect.CodeFailedPrecondition
	case errors.Is(err, blob.ErrQuota), errors.Is(err, auth.ErrEmailChangeCooldown),
		errors.Is(err, auth.ErrMFAAttempts),
		errors.Is(err, auth.ErrPasskeyLimit), errors.Is(err, auth.ErrPasskeyBusy), errors.Is(err, auth.ErrOIDCLimit):
		code = connect.CodeResourceExhausted
	case errors.Is(err, auth.ErrEmailChangeDelivery), errors.Is(err, auth.ErrOIDCUnavailable), errors.Is(err, authzen.ErrUnavailable), errors.Is(err, relay.ErrCodexLoginFailed):
		code = connect.CodeUnavailable
	case errors.Is(err, relay.ErrCodexLoginExpired), errors.Is(err, relay.ErrCodexReauthRequired),
		errors.Is(err, relay.ErrUpstreamUnavailable), errors.Is(err, relay.ErrRevision), errors.Is(err, auth.ErrBusy), errors.Is(err, auth.ErrProtected), errors.Is(err, auth.ErrInactive), errors.Is(err, host.ErrArchived), errors.Is(err, host.ErrBusy), errors.Is(err, host.ErrConfirmation), errors.Is(err, host.ErrStalePlan), errors.Is(err, chats.ErrStaleRetry), errors.Is(err, chats.ErrStaleContinue):
		code = connect.CodeFailedPrecondition
	case errors.Is(err, fs.ErrPermission):
		code = connect.CodePermissionDenied
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	default:
		if s.Log != nil {
			s.Log.ErrorContext(ctx, "request failed", "error_type", ErrorType(err))
		}
		return connect.NewError(connect.CodeInternal, rpcErrorMessage{message: "Internal server error"})
	}
	return ConnectError(code, err)
}

func AsAccount(value *ent.Account) *v1.Account {
	if value == nil {
		return nil
	}
	return &v1.Account{Id: value.ID, Email: value.Email, NostrPubkey: value.NostrPubkey,
		DisplayName: value.DisplayName, EffectiveDisplayName: profiles.EffectiveDisplayName(value),
		Admin: value.Admin, DetailsLive: value.DetailsLive, Disabled: value.Disabled, CreatedAt: value.CreatedAt}
}

func Response[T any](msg *T, err error) (*connect.Response[T], error) {
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(msg), nil
}

func AppendMapped[S, T any](dst []T, values []S, convert func(S) T) []T {
	for _, v := range values {
		dst = append(dst, convert(v))
	}
	return dst
}
