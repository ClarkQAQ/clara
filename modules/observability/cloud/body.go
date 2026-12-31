package requestlog

const (
	DefaultBodyLimit = 2 << 20
	JSONFormat       = "application/json"

	StateSaved       = "saved"
	StatePending     = "pending"
	StateDisabled    = "disabled"
	StateTooLarge    = "too_large"
	StateUnavailable = "unavailable"
	StateInterrupted = "interrupted"
	StateIncomplete  = "incomplete"
	StateOmitted     = "omitted"
	StatePrivate     = "private"
	StateEmpty       = "empty"
	StateInvalidJSON = "invalid_json"
	StateNoFinal     = "no_final"
)

type Body struct {
	State  string `json:"state"`
	Format string `json:"format,omitempty"`
	Data   []byte `json:"data,omitempty"`
}

type Capture struct {
	limit int
	body  Body
}

func NewCapture(enabled bool, limit int) *Capture {
	state := StateDisabled
	if enabled {
		state = StateSaved
	}
	return &Capture{limit: limit, body: Body{State: state}}
}

func (c *Capture) Append(data []byte) {
	if c.body.State != StateSaved {
		return
	}
	if len(data) > c.limit-len(c.body.Data) {
		c.body.Data = nil
		c.body.State = StateTooLarge
		return
	}
	c.body.Data = append(c.body.Data, data...)
}

func (c *Capture) Body(format string) Body {
	body := c.body
	body.Format = format
	return body
}
