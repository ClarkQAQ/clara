// Package automation defines the Cloud personal agent's rule and history tools.
package automation

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"

	automations "clara/internal/selected/automation/cloud"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/model/schema"
	"clara/pkg/tool"
)

type Entry struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Next    int64  `json:"next_at,omitempty"`
	Enabled bool   `json:"enabled"`
}

type List struct {
	Rules []Entry `json:"rules"`
}

type History struct {
	Runs       []automations.AutomationRunSummary `json:"runs"`
	NextBefore string                             `json:"next_before,omitempty"`
}

type Triggered struct {
	RunID string `json:"run_id"`
}

type Removed struct {
	ID string `json:"id"`
}

type Input struct {
	ID           string  `json:"id,omitempty" description:"Automation ID from list or make."`
	Kind         string  `json:"kind,omitempty" enum:"cron,inbox,imap" description:"Schedule, HTTP inbox or new IMAP email."`
	Query        string  `json:"query,omitempty" description:"Search titles, trigger types and prompts."`
	Title        *string `json:"title,omitempty"`
	Prompt       *string `json:"prompt,omitempty" description:"Task instructions for the personal agent."`
	Expression   *string `json:"expression,omitempty" description:"Five cron fields in UTC. Prefix with CRON_TZ=Asia/Shanghai or another IANA time zone to use local time."`
	Enabled      *bool   `json:"enabled,omitempty" description:"Whether to accept automatic triggers. Defaults to true on creation."`
	IMAPHost     *string `json:"imap_host,omitempty"`
	IMAPPort     *int    `json:"imap_port,omitempty"`
	IMAPUsername *string `json:"imap_username,omitempty"`
	IMAPMailbox  *string `json:"imap_mailbox,omitempty"`
	IMAPPassword string  `json:"imap_password,omitempty" description:"Required on creation and when changing the IMAP endpoint or username."`
	Before       string  `json:"before,omitempty" description:"next_before from the preceding history page."`
}

const settings = "title prompt expression enabled imap_host imap_port imap_username imap_mailbox imap_password"

var operations = []struct {
	name, fields, required, description string
	effect                              tool.Effect
	output                              json.RawMessage
}{
	{"list", "query", "", "List or search automation rules and their next trigger time.", tool.EffectRead, tool.ResultSchema[List]()},
	{"make", "kind " + settings, "kind title prompt", "Create a recurring cron, HTTP inbox or IMAP rule for the personal agent.", tool.EffectState, tool.ResultSchema[automations.Automation]()},
	{"config", "id", "id", "Inspect rule settings, schedule and IMAP status. Times are Unix milliseconds.", tool.EffectRead, tool.ResultSchema[automations.Automation]()},
	{"configure", "id " + settings, "id", "Patch a rule or toggle enabled. Its trigger kind is fixed.", tool.EffectState, tool.ResultSchema[automations.Automation]()},
	{"run", "id", "id", "Queue one manual run of a cron rule, including a paused one.", tool.EffectState, tool.ResultSchema[Triggered]()},
	{"runs", "id before", "id", "Read run history with state and timestamps in Unix milliseconds. Continue with next_before.", tool.EffectRead, tool.ResultSchema[History]()},
	{"remove", "id", "id", "Delete a rule and discard pending deliveries.", tool.EffectDelete, tool.ResultSchema[Removed]()},
}

func Tools(run func(context.Context, string, Input, string) (any, error)) []tool.Tool {
	params := schema.ToParameters(schema.Generate(reflect.TypeFor[Input]()))
	items := make([]tool.Tool, 0, len(operations))
	for _, op := range operations {
		fields := make(map[string]any)
		for _, key := range strings.Fields(op.fields) {
			fields[key] = params[key]
		}
		input := map[string]any{"type": "object", "properties": fields, "additionalProperties": false}
		if op.required != "" {
			input["required"] = strings.Fields(op.required)
		}
		if op.name == "configure" {
			input["minProperties"] = 2
		}
		raw, err := json.Marshal(input)
		if err != nil {
			panic(err)
		}
		def := tool.Definition{Name: "clara__automation__" + op.name, Description: op.description, Effects: []tool.Effect{op.effect}, ParallelSafe: op.effect == tool.EffectRead, InputSchema: raw, OutputSchema: op.output}
		items = append(items, tool.FuncWithCall(def, func(ctx context.Context, in Input, call model.ToolCall) (tool.Result, error) {
			result, err := run(ctx, op.name, in, core.ScriptRequestID(ctx, call.ID))
			if err != nil {
				return tool.ErrorResult(err.Error()), nil
			}
			raw, err := json.Marshal(result)
			if err != nil {
				return tool.Result{}, err
			}
			out := tool.TextResult(string(raw))
			out.ScriptValue = result
			return out, nil
		}))
	}
	return items
}
