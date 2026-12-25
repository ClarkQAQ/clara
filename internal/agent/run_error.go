package agent

import (
	"errors"
	"fmt"

	"clara/internal/apperror"
	"clara/internal/relay"
	"clara/pkg/core"
)

var errAgentContextLimit = errors.New("agent context limit exceeded")

type checkpointError struct{ cause error }

func (e *checkpointError) Error() string { return e.cause.Error() }
func (e *checkpointError) Unwrap() error { return e.cause }

func runFailureDetail(turn string, err error) string {
	var checkpoint *checkpointError
	switch {
	case errors.Is(err, core.ErrOutputTruncated):
		return formatRunFailure(turn, relay.Failure{Code: "model_output_truncated", Message: core.ErrOutputTruncated.Error()})
	case errors.Is(err, errAgentContextLimit):
		return formatRunFailure(turn, relay.Failure{Code: "agent_context_limit", Message: "The execution context exceeds the service storage limit."})
	case errors.As(err, &checkpoint):
		return formatRunFailure(turn, relay.Failure{Code: "checkpoint_write_failed", Message: "Could not save execution progress."})
	default:
		return formatRunFailure(turn, relay.DiagnoseFailure(err))
	}
}

func formatRunFailure(turn string, failure relay.Failure) string {
	if failure.Code == "" {
		failure = relay.Failure{Code: "run_failed", Message: "The run did not finish. Check the model or service status and try again."}
	}
	detail := failure.Message + "\nError code: " + failure.Code
	if failure.HTTPStatus != 0 {
		detail += fmt.Sprintf(" · HTTP %d", failure.HTTPStatus)
	}
	return apperror.Encode(apperror.Detail{Reason: failure.Code, UpstreamHTTPStatus: failure.HTTPStatus}, detail+"\nRun ID: "+turn)
}

func storedStatus(reason, message string) string {
	return apperror.Encode(apperror.Detail{Reason: reason}, message)
}
