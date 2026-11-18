package requestlog

const DefaultBodyLimit = 2 << 20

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
	state := "disabled"
	if enabled {
		state = "saved"
	}
	return &Capture{limit: limit, body: Body{State: state}}
}

func (c *Capture) Append(data []byte) {
	if c.body.State != "saved" {
		return
	}
	if len(data) > c.limit-len(c.body.Data) {
		c.body.Data = nil
		c.body.State = "too_large"
		return
	}
	c.body.Data = append(c.body.Data, data...)
}

func (c *Capture) Body(format string) Body {
	body := c.body
	body.Format = format
	return body
}
