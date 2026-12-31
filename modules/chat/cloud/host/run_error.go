package host

import (
	"errors"
	"fmt"

	"clara/internal/apperror"
	"clara/internal/selected/models/cloud"
	"clara/pkg/core"
)

type CheckpointError struct{ Cause error }

func (e *CheckpointError) Error() string { return e.Cause.Error() }

func (e *CheckpointError) Unwrap() error { return e.Cause }

func RunFailureDetail(turn string, err error) string {
	var checkpoint *CheckpointError
	switch {
	case errors.Is(err, core.ErrOutputTruncated):
		return FormatRunFailure(turn, relay.Failure{Code: "model_output_truncated", Message: core.ErrOutputTruncated.Error()})
	case errors.As(err, &checkpoint):
		return FormatRunFailure(turn, relay.Failure{Code: "checkpoint_write_failed", Message: "Could not save execution progress."})
	default:
		return FormatRunFailure(turn, relay.DiagnoseFailure(err))
	}
}

func FormatRunFailure(turn string, failure relay.Failure) string {
	if failure.Code == "" {
		failure = relay.Failure{Code: "run_failed", Message: "The run did not finish. Check the model or service status and try again."}
	}
	detail := failure.Message + "\nError code: " + failure.Code
	if failure.HTTPStatus != 0 {
		detail += fmt.Sprintf(" · HTTP %d", failure.HTTPStatus)
	}
	return apperror.Encode(apperror.Detail{Reason: failure.Code, UpstreamHTTPStatus: failure.HTTPStatus}, detail+"\nRun ID: "+turn)
}

func StoredStatus(reason, message string) string {
	return apperror.Encode(apperror.Detail{Reason: reason}, message)
}
