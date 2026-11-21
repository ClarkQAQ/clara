package agent

import (
	"errors"
	"fmt"

	"clara-cloud/internal/relay"
)

var errAgentContextLimit = errors.New("agent context limit exceeded")

type checkpointError struct{ cause error }

func (e *checkpointError) Error() string { return e.cause.Error() }
func (e *checkpointError) Unwrap() error { return e.cause }

func runFailureDetail(turn string, err error) string {
	var checkpoint *checkpointError
	switch {
	case errors.Is(err, errAgentContextLimit):
		return formatRunFailure(turn, relay.Failure{Code: "agent_context_limit", Message: "本轮的执行上下文超出了服务的存储上限。"})
	case errors.As(err, &checkpoint):
		return formatRunFailure(turn, relay.Failure{Code: "checkpoint_write_failed", Message: "保存本轮执行进度失败。"})
	default:
		return formatRunFailure(turn, relay.DiagnoseFailure(err))
	}
}

func formatRunFailure(turn string, failure relay.Failure) string {
	if failure.Code == "" {
		failure = relay.Failure{Code: "run_failed", Message: "运行未完成。请检查模型或服务状态后重试。"}
	}
	detail := failure.Message + "\n错误代码：" + failure.Code
	if failure.HTTPStatus != 0 {
		detail += fmt.Sprintf(" · HTTP %d", failure.HTTPStatus)
	}
	return detail + "\n运行 ID：" + turn
}
