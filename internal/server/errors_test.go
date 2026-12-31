package server

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"clara/internal/apperror"
	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	"clara/internal/selected/cloud/cloud/endpoint"
	device "clara/internal/selected/devices/cloud"
	"connectrpc.com/connect"
)

func requireErrorDetail(t *testing.T, err error, reason string) *v1.ErrorDetail {
	t.Helper()
	var rpcErr *connect.Error
	if !errors.As(err, &rpcErr) || len(rpcErr.Details()) != 1 {
		t.Fatalf("expected one Connect error detail, got %v", err)
	}
	wireDetail := rpcErr.Details()[0]
	if got := wireDetail.Type(); got != "cloud.v1.ErrorDetail" {
		t.Fatalf("unexpected error detail type %q", got)
	}
	detail, decodeErr := wireDetail.Value()
	if decodeErr != nil {
		t.Fatal(decodeErr)
	}
	wire, ok := detail.(*v1.ErrorDetail)
	if !ok || wire.GetReason() != reason {
		t.Fatalf("got detail %v, want reason %q", detail, reason)
	}
	return wire
}

func TestRPCErrorDoesNotExposePrivateContext(t *testing.T) {
	s := &Server{}
	const private = "private diagnostic context"
	err := s.endpoints().RPCError(t.Context(), fmt.Errorf("%s: %w", private, auth.ErrSecurityVerification))
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || !errors.Is(err, auth.ErrSecurityVerification) {
		t.Fatalf("unexpected error %v", err)
	}
	requireErrorDetail(t, err, "security_verification_required")
	if strings.Contains(err.Error(), private) {
		t.Fatalf("Connect error leaked private context: %v", err)
	}
	err = s.endpoints().RPCError(t.Context(), errors.New(private))
	if connect.CodeOf(err) != connect.CodeInternal || strings.Contains(err.Error(), private) {
		t.Fatalf("unexpected internal error %v", err)
	}
}

func TestStoredErrorKeepsLegacyTextAndDecodesDetails(t *testing.T) {
	const legacy = "Legacy error"
	const reason = "upstream_rate_limit"
	value := apperror.Encode(apperror.Detail{
		Reason: reason, Params: map[string]string{"run_id": "turn-1"}, UpstreamHTTPStatus: 429,
	}, "The provider rate limit was reached")

	message, detail := endpoint.StoredError(value)
	if message != "The provider rate limit was reached" || detail.GetReason() != reason ||
		detail.GetUpstreamHttpStatus() != 429 || detail.GetParams()["run_id"] != "turn-1" {
		t.Fatalf("unexpected stored error %q, %v", message, detail)
	}
	message, detail = endpoint.StoredError(legacy)
	if message != legacy || detail != nil {
		t.Fatalf("unexpected legacy error %q, %v", message, detail)
	}
}

func TestRPCDeviceErrors(t *testing.T) {
	s := &Server{}
	for reason, code := range map[string]connect.Code{
		device.DesktopNotDispatched:    connect.CodeUnavailable,
		device.DesktopOutcomeUnknown:   connect.CodeUnavailable,
		device.DesktopReadIncomplete:   connect.CodeUnavailable,
		device.DesktopOutputIncomplete: connect.CodeUnavailable,
		"device_offline":               connect.CodeUnavailable,
		device.DesktopSessionChanged:   connect.CodeFailedPrecondition,
		device.DesktopPaused:           connect.CodeFailedPrecondition,
	} {
		err := s.endpoints().RPCError(t.Context(), fmt.Errorf("terminal: %w", apperror.New(reason, "Device request failed")))
		if connect.CodeOf(err) != code {
			t.Fatalf("%s: %v", reason, err)
		}
		requireErrorDetail(t, err, reason)
	}
}
