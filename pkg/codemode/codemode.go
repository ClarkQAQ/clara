// Package codemode runs an async JavaScript function against a host tool catalog.
// A journal can resume the function from receipts without repeating tool effects.
package codemode

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"time"
)

var (
	// ErrParked means the host will provide a result on a later Run.
	ErrParked = errors.New("code mode is waiting for a tool result")
	// ErrUncertain leaves the script suspended until a missing receipt is reconciled.
	ErrUncertain = errors.New("tool outcome is unknown")
	// ErrStop ends a script successfully without running its continuation.
	ErrStop     = errors.New("tool ended the turn")
	ErrDiverged = errors.New("code mode replay diverged")
)

type Tool struct {
	Group                string          `json:"group,omitempty"`
	Direct               bool            `json:"direct,omitempty"`
	Name                 string          `json:"name"`
	Namespace            string          `json:"namespace,omitempty"`
	NamespaceDescription string          `json:"namespaceDescription,omitempty"`
	Aliases              []string        `json:"aliases,omitempty"`
	Description          string          `json:"description,omitempty"`
	Instructions         string          `json:"instructions,omitempty"`
	Schema               json.RawMessage `json:"schema,omitempty"`
	OutputSchema         json.RawMessage `json:"outputSchema,omitempty"`
}

type Options struct {
	ID, Code string
	Tools    []Tool
	Store    map[string]json.RawMessage
	Parallel int
	Timeout  time.Duration
	// Dispatch this submission alone, after preceding calls. Only ErrStop ends the script.
	FinalTool string

	// Call and Recover may run concurrently. Recover handles previously sent
	// requests exclusively. It must never blindly resend a pending mutation.
	// A non-nil JSON value with an ordinary error becomes error.structuredOutput.
	Call    func(ctx context.Context, id, name string, args json.RawMessage) (any, error)
	Recover func(context.Context, Call) (any, error)
	// Run has exclusive use of Journal. Save must persist the provided state
	// before returning. Commit Result.Writes when saving a successful result.
	Journal *Journal
	Save    func(context.Context, *Journal) error
}

type Image struct {
	Data      string `json:"data,omitempty"`
	MimeType  string `json:"mimeType,omitempty"`
	Note      string `json:"note,omitempty"`
	Reference string `json:"reference,omitempty"`
}

type Result struct {
	Text            string  `json:"text"`
	Preview         string  `json:"preview"`
	MaxOutputTokens *int    `json:"max_output_tokens,omitempty"`
	Images          []Image `json:"images,omitempty"`
	// ImageOffsets gives each image's UTF-8 byte position in Text. A shortened
	// Preview has its own offsets. Missing offsets put images after the text.
	ImageOffsets        []int `json:"image_offsets,omitempty"`
	PreviewImageOffsets []int `json:"preview_image_offsets,omitempty"`
	// Store is the successful script's full snapshot. A nil write deletes a key.
	Store   map[string]json.RawMessage `json:"store"`
	Writes  map[string]json.RawMessage `json:"writes,omitempty"`
	Calls   []Call                     `json:"calls,omitempty"`
	Error   string                     `json:"error,omitempty"`
	Stopped bool                       `json:"stopped,omitempty"`
}

type Call struct {
	ID      string          `json:"id"`
	Name    string          `json:"name"`
	Args    json.RawMessage `json:"args"`
	Status  string          `json:"status"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   string          `json:"error,omitempty"`
	Stopped bool            `json:"stopped,omitempty"`
	// Issued is the number of results received by JS before this call.
	Issued int `json:"issued"`
}

type Delivery struct {
	Index int   `json:"index"`
	At    int64 `json:"at"`
}

type Journal struct {
	Version    string                     `json:"version"`
	ID         string                     `json:"id"`
	Code       string                     `json:"code"`
	Tools      []Tool                     `json:"tools"`
	Store      map[string]json.RawMessage `json:"store"`
	StartedAt  int64                      `json:"started_at"`
	Deadline   int64                      `json:"deadline,omitempty"`
	Seed       uint64                     `json:"seed"`
	Calls      []Call                     `json:"calls,omitempty"`
	Deliveries []Delivery                 `json:"deliveries,omitempty"`
	Result     *Result                    `json:"result,omitempty"`
	FinalTool  string                     `json:"final_tool,omitempty"`
}

type journalJSON Journal

// MarshalJSON stores a completed script's receipts once. The initial store
// plus the final writes reconstruct the snapshot, including explicit nulls.
func (j Journal) MarshalJSON() ([]byte, error) {
	if j.Result != nil {
		r := *j.Result
		r.Calls = nil
		if r.Preview == r.Text {
			r.Preview = ""
		}
		if r.Store != nil {
			r.Store = make(map[string]json.RawMessage, len(r.Writes))
			r.Writes = make(map[string]json.RawMessage, len(r.Writes))
			for key, value := range j.Result.Writes {
				r.Writes[key] = nil
				if value != nil {
					r.Store[key] = value
				}
			}
		}
		j.Result = &r
	}
	return json.Marshal(journalJSON(j))
}

// UnmarshalJSON also accepts earlier checkpoints containing a full result.
func (j *Journal) UnmarshalJSON(data []byte) error {
	var saved journalJSON
	if err := json.Unmarshal(data, &saved); err != nil {
		return err
	}
	*j = Journal(saved)
	if r := j.Result; r != nil {
		r.Calls = j.Calls
		if r.Preview == "" {
			r.Preview = r.Text
		}
		if r.Store != nil {
			for key := range r.Writes {
				r.Writes[key] = r.Store[key]
			}
			for key, value := range j.Store {
				if _, changed := r.Writes[key]; !changed {
					r.Store[key] = value
				}
			}
		}
	}
	return nil
}

// Bump for changes to the engine or the execution contract.
const version = "moejs/v0.2.0-alpha.7/clara/2"

type directive struct {
	TimeoutMS       *int64 `json:"timeout_ms"`
	MaxOutputTokens *int   `json:"max_output_tokens"`
}

func parse(code string) (directive, error) {
	const prefix = "// @options:"
	var d directive
	first, body, _ := strings.Cut(code, "\n")
	for line := range strings.SplitSeq(body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), prefix) {
			return d, errors.New("// @options: must be on the first line")
		}
	}
	if raw, ok := strings.CutPrefix(strings.TrimSpace(first), prefix); ok {
		code = body
		raw = strings.TrimSpace(raw)
		if !strings.HasPrefix(raw, "{") || !json.Valid([]byte(raw)) {
			return d, errors.New("@options must contain one JSON object")
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &fields); err != nil {
			return d, err
		}
		for name, v := range fields {
			switch name {
			case "timeout_ms":
				if json.Unmarshal(v, &d.TimeoutMS) != nil || d.TimeoutMS == nil || *d.TimeoutMS <= 0 {
					return d, errors.New("timeout_ms must be a positive integer")
				}
			case "max_output_tokens":
				if json.Unmarshal(v, &d.MaxOutputTokens) != nil || d.MaxOutputTokens == nil || *d.MaxOutputTokens < 0 {
					return d, errors.New("max_output_tokens must be a non-negative integer")
				}
			default:
				return d, fmt.Errorf("unsupported @options field %q", name)
			}
		}
	}
	if strings.TrimSpace(code) == "" {
		return d, errors.New("expected a JavaScript function body")
	}
	return d, nil
}

func (j *Journal) fingerprint() (string, error) {
	start := *j
	start.Version, start.Calls, start.Deliveries, start.Result = "", nil, nil, nil
	b, err := json.Marshal(journalJSON(start))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s/%x", version, sha256.Sum256(b)), nil
}

func (j *Journal) init(o Options, d directive) error {
	start := time.Now()
	*j = Journal{ID: o.ID, Code: o.Code, FinalTool: o.FinalTool, StartedAt: start.UnixMilli(), Seed: rand.Uint64(), Tools: slices.Clone(o.Tools), Store: maps.Clone(o.Store)}
	if d.TimeoutMS != nil {
		if *d.TimeoutMS > (1<<63-1)-j.StartedAt {
			return errors.New("timeout_ms exceeds the absolute millisecond timestamp range")
		}
		j.Deadline = j.StartedAt + *d.TimeoutMS
	}
	if o.Timeout > 0 {
		deadline := start.Add(o.Timeout).UnixMilli()
		if j.Deadline == 0 || deadline < j.Deadline {
			j.Deadline = deadline
		}
	}
	var err error
	j.Version, err = j.fingerprint()
	return err
}

// Resolve records a recovered receipt or waiting state outside Run. The host
// can resolve several calls in delivery order and save before resuming.
func (j *Journal) Resolve(id string, value any, err error) error {
	for i := range j.Calls {
		if j.Calls[i].ID == id {
			return j.record(i, value, err)
		}
	}
	return fmt.Errorf("%w: unknown call %q", ErrDiverged, id)
}

func (j *Journal) record(index int, value any, err error) error {
	call := &j.Calls[index]
	if j.Result != nil || (call.Status != "running" && call.Status != "parked") {
		return fmt.Errorf("%w: call %q is %s", ErrDiverged, call.ID, call.Status)
	}
	switch {
	case errors.Is(err, ErrUncertain):
		return fmt.Errorf("%w: %s (%s)", err, call.ID, call.Name)
	case errors.Is(err, ErrParked):
		call.Status = "parked"
		return nil
	case err == nil || errors.Is(err, ErrStop):
		data, encodeErr := json.Marshal(value)
		if encodeErr != nil {
			err = fmt.Errorf("cannot encode %s result: %w", call.Name, encodeErr)
		} else {
			call.Status, call.Result, call.Stopped = "ok", data, err != nil
			err = nil
		}
	}
	if err != nil {
		call.Status, call.Error = "error", err.Error()
		if value != nil {
			if data, encodeErr := json.Marshal(value); encodeErr == nil {
				call.Result = data
			}
		}
	}
	j.Deliveries = append(j.Deliveries, Delivery{Index: index, At: time.Now().UnixMilli()})
	return nil
}

// JSON checkpoints may escape HTML characters in previously compact arguments.
func sameArgs(a, b json.RawMessage) bool {
	if bytes.Equal(a, b) {
		return true
	}
	x, ex := json.Marshal(a)
	y, ey := json.Marshal(b)
	return ex == nil && ey == nil && bytes.Equal(x, y)
}
