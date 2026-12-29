package device

import (
	"cmp"
	"context"
	"errors"
	"io"
	"slices"
	"sync"
	"time"
	"unicode/utf8"

	ent "clara/ent/cloud"
	"clara/ent/cloud/account"
	"clara/ent/cloud/desktopdevice"
	"clara/ent/cloud/session"
	"clara/internal/apperror"
	"clara/internal/auth"
	"clara/pkg/appwire"
	"clara/pkg/tool"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/util/errs"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

var (
	errOffline = errors.New("desktop device is offline")
	errPaused  = errors.New("desktop device is paused")
)

type desktopKey struct{ account, id string }

type desktopHub struct {
	// Serialize registration and changes to the persisted enabled state.
	changes sync.Mutex
	mu      sync.Mutex
	links   map[desktopKey]*desktopLink
}

type Desktop struct {
	ID, Name, Platform, SessionID string
	Online, Enabled               bool
	LastSeenAt                    int64
	Home, Shell                   string
}

type desktopReply struct {
	listing     bool
	entries     []corefs.Entry
	done        chan appwire.DesktopResponse
	ready       chan struct{}
	stream      bool
	interrupted error
	incomplete  bool
	output      []byte
}

// accept is called under desktopLink.mu. The final offset also detects a
// missing last chunk even when the command itself returned exit code zero.
func (r *desktopReply) accept(frame appwire.DesktopResponse) bool {
	if r.listing {
		invalidChunk := frame.More && (len(frame.Entries) == 0 || frame.Code != "" || frame.Error != "")
		invalidFinal := !frame.More && (len(frame.Entries) != 0 || frame.Error != "" && frame.Code == "")
		if frame.Offset != int64(len(r.entries)) || invalidChunk || invalidFinal {
			frame.Entries = nil
			frame.Code, frame.Error = errs.CodeInternal, "Incomplete desktop directory listing."
		} else if frame.More {
			r.entries = append(r.entries, frame.Entries...)
			return false
		} else if frame.Code == "" {
			frame.Entries = r.entries
		}
	}
	if r.stream {
		invalidChunk := frame.More && (len(frame.Data) == 0 || frame.Code != "" || frame.Error != "")
		invalidFinal := !frame.More && (len(frame.Data) != 0 || frame.Error != "" && frame.Code == "")
		if frame.Offset != int64(len(r.output)) || frame.Output != "" || invalidChunk || invalidFinal {
			frame.Code, frame.Error = errs.CodeInternal, "Incomplete desktop command output (invalid stream frame)."
			r.incomplete = true
			if frame.More {
				r.interrupted = errors.New(frame.Error)
			}
		} else if frame.More {
			r.output = append(r.output, frame.Data...)
			select {
			case r.ready <- struct{}{}:
			default:
			}
			return false
		}
		frame.Output = string(r.output)
	}
	r.done <- frame
	return true
}

type desktopLink struct {
	ctx         context.Context
	cancel      context.CancelFunc
	conn        *websocket.Conn
	id, session string
	hello       appwire.DesktopHello
	verify      func(context.Context) error

	mu       sync.Mutex
	enabled  bool
	sequence uint64
	pending  map[uint64]*desktopReply
}

func (h *desktopHub) lookup(key desktopKey) *desktopLink {
	h.mu.Lock()
	defer h.mu.Unlock()
	if link := h.links[key]; link != nil && link.ctx.Err() == nil {
		return link
	}
	return nil
}

// Desktops includes disconnected installations until the corresponding session is revoked.
func (s *Service) Desktops(ctx context.Context, account string) ([]Desktop, error) {
	if s == nil {
		return nil, nil
	}
	return s.listDesktops(ctx, s.DB.Client, account)
}

func (s *Service) listDesktops(ctx context.Context, client *ent.Client, account string) ([]Desktop, error) {
	rows, err := client.DesktopDevice.Query().Where(desktopdevice.AccountIDEQ(account)).All(ctx)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	logins, err := client.Session.Query().Where(session.AccountIDEQ(account), session.DesktopEQ(true)).
		Select(session.FieldID, session.FieldClientID, session.FieldPlatform).All(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*ent.Session, len(logins))
	for _, login := range logins {
		byID[login.ClientID] = login
	}
	var list []Desktop
	for _, row := range rows {
		login := byID[row.DeviceID]
		if login == nil {
			continue
		}
		item := Desktop{ID: row.DeviceID, Name: cmp.Or(row.CustomName, row.Name), LastSeenAt: row.LastSeenAt, Enabled: row.Enabled,
			SessionID: login.ID, Platform: login.Platform}
		if l := s.desktops.lookup(desktopKey{account, row.DeviceID}); l != nil && l.session == login.ID {
			item.Online, item.Home, item.Shell = true, l.hello.Home, l.hello.Shell
		}
		list = append(list, item)
	}
	slices.SortFunc(list, func(a, b Desktop) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	return list, nil
}

func (s *Service) RenameDesktop(ctx context.Context, accountID, id, name string) error {
	name = auth.NormalizeDesktopName(name)
	if name == "" || utf8.RuneCountInString(name) > auth.DesktopNameLimit {
		return apperror.Wrap(ErrInvalid, "desktop_name_invalid", "Device names must contain 1 to 80 characters.", nil)
	}
	details := map[string]any{"device_id": id, "name": name}
	return s.change(ctx, accountID, "account.desktop.rename", details, func(tx *ent.Tx) error {
		n, err := tx.DesktopDevice.Update().Where(
			desktopdevice.AccountIDEQ(accountID), desktopdevice.DeviceIDEQ(id),
			desktopdevice.HasAccountWith(account.HasSessionsWith(session.DesktopEQ(true), session.ClientIDEQ(id))),
		).SetCustomName(name).Save(ctx)
		if err == nil && n == 0 {
			return &ent.NotFoundError{}
		}
		return err
	})
}

func (s *Service) SetDesktopEnabled(ctx context.Context, account, id string, enabled bool) error {
	s.desktops.changes.Lock()
	defer s.desktops.changes.Unlock()
	details := map[string]any{"device_id": id, "enabled": enabled}
	err := s.change(ctx, account, "account.desktop.status", details, func(tx *ent.Tx) error {
		n, err := tx.DesktopDevice.Update().Where(desktopdevice.AccountIDEQ(account), desktopdevice.DeviceIDEQ(id)).
			SetEnabled(enabled).Save(ctx)
		if err == nil && n == 0 {
			return &ent.NotFoundError{}
		}
		return err
	})
	if err == nil {
		if link := s.desktops.lookup(desktopKey{account, id}); link != nil {
			link.setEnabled(enabled)
		}
		s.DB.NotifyAccountActivity(account)
	}
	return err
}

func (s *Service) register(ctx context.Context, key desktopKey, name string, link *desktopLink) error {
	h := &s.desktops
	h.changes.Lock()
	defer h.changes.Unlock()
	var enabled bool
	if err := link.verify(ctx); err != nil {
		return err
	}
	if err := s.write(ctx, key.account, func(tx *ent.Tx) error {
		now := time.Now().UnixMilli()
		err := tx.DesktopDevice.Create().SetAccountID(key.account).SetDeviceID(key.id).SetName(name).SetLastSeenAt(now).
			OnConflictColumns(desktopdevice.FieldAccountID, desktopdevice.FieldDeviceID).SetName(name).SetLastSeenAt(now).Exec(ctx)
		if err != nil {
			return err
		}
		row, err := tx.DesktopDevice.Query().Where(desktopdevice.AccountIDEQ(key.account), desktopdevice.DeviceIDEQ(key.id)).Only(ctx)
		if err == nil {
			enabled = row.Enabled
		}
		return err
	}); err != nil {
		return err
	}
	link.setEnabled(enabled)
	h.mu.Lock()
	if h.links == nil {
		h.links = make(map[desktopKey]*desktopLink)
	}
	old := h.links[key]
	h.links[key] = link
	h.mu.Unlock()
	if old != nil {
		old.cancel()
	}
	s.DB.NotifyAccountActivity(key.account)
	return nil
}

func (s *Service) disconnect(key desktopKey, link *desktopLink) {
	link.cancel()
	h := &s.desktops
	h.mu.Lock()
	if h.links[key] != link {
		h.mu.Unlock()
		return
	}
	delete(h.links, key)
	now := time.Now().UnixMilli()
	h.mu.Unlock()
	s.DB.NotifyAccountActivity(key.account)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(link.ctx), 2*time.Second)
	defer cancel()
	_ = s.DB.Write(ctx, func(tx *ent.Tx) error {
		return tx.DesktopDevice.Update().Where(desktopdevice.AccountIDEQ(key.account), desktopdevice.DeviceIDEQ(key.id),
			desktopdevice.LastSeenAtLT(now)).SetLastSeenAt(now).Exec(ctx)
	})
}

// CheckDesktops closes revoked connections without waiting for the next heartbeat.
func (s *Service) CheckDesktops(ctx context.Context, account string) {
	if s == nil {
		return
	}
	h := &s.desktops
	h.mu.Lock()
	var links []*desktopLink
	for key, link := range h.links {
		if key.account == account {
			links = append(links, link)
		}
	}
	h.mu.Unlock()
	for _, link := range links {
		_ = link.check(ctx)
	}
}

func (s *Service) ServeDesktop(parent context.Context, login *ent.Session, conn *websocket.Conn, verify func(context.Context) error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	key := desktopKey{login.AccountID, login.ClientID}
	link := &desktopLink{ctx: ctx, cancel: cancel, conn: conn, id: key.id, session: login.ID, verify: verify, pending: make(map[uint64]*desktopReply)}
	helloCtx, stop := context.WithTimeout(ctx, 10*time.Second)
	err := wsjson.Read(helloCtx, conn, &link.hello)
	stop()
	if err != nil || link.hello.Home == "" {
		return
	}
	conn.SetReadLimit(64 << 20)
	if err := s.register(ctx, key, login.DeviceName, link); err != nil {
		_ = conn.Close(websocket.StatusInternalError, "Could not register the desktop device")
		return
	}
	defer s.disconnect(key, link)
	go link.monitor()
	for {
		var response appwire.DesktopResponse
		if err := wsjson.Read(ctx, conn, &response); err != nil {
			return
		}
		link.mu.Lock()
		if reply := link.pending[response.ID]; reply != nil && reply.accept(response) {
			delete(link.pending, response.ID)
		}
		link.mu.Unlock()
	}
}

func (l *desktopLink) check(ctx context.Context) error {
	err := l.verify(ctx)
	if errors.Is(err, auth.ErrCredentials) {
		_ = l.conn.Close(websocket.StatusPolicyViolation, "Device authorization revoked")
		l.cancel()
		return errOffline
	}
	return err
}

func (l *desktopLink) monitor() {
	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-l.ctx.Done():
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(l.ctx, 5*time.Second)
			err := l.check(ctx)
			if err == nil {
				err = l.conn.Ping(ctx)
			}
			cancel()
			if err != nil {
				l.cancel()
				return
			}
		}
	}
}

// The caller holds mu so a pause cannot be overtaken by another request.
func (l *desktopLink) send(r appwire.DesktopRequest) error {
	ctx, cancel := context.WithTimeout(l.ctx, 5*time.Second)
	defer cancel()
	if err := wsjson.Write(ctx, l.conn, r); err != nil {
		l.cancel()
		return errOffline
	}
	return nil
}

func (l *desktopLink) setEnabled(enabled bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.enabled = enabled
	if !enabled {
		for id, reply := range l.pending {
			delete(l.pending, id)
			reply.interrupted = errPaused
			reply.done <- appwire.DesktopResponse{Output: string(reply.output)}
		}
	}
	_ = l.send(appwire.DesktopRequest{Method: "state", Enabled: enabled})
}

func (l *desktopLink) call(ctx context.Context, request appwire.DesktopRequest) (appwire.DesktopResponse, error) {
	return l.callReader(ctx, request, nil)
}

func (l *desktopLink) callReader(ctx context.Context, request appwire.DesktopRequest, body io.Reader) (appwire.DesktopResponse, error) {
	var empty appwire.DesktopResponse
	if l.ctx.Err() != nil {
		return empty, desktopFailure(ctx, l.id, DesktopNotDispatched, errOffline)
	}
	if err := l.check(ctx); err != nil {
		return empty, desktopFailure(ctx, l.id, DesktopNotDispatched, err)
	}
	readOnly := request.Method == "read" || request.Method == "stat" || request.Method == "list" || request.Method == "list.stream" || request.Method == "realpath" || request.Method == "terminal.read"
	monitor, _ := ctx.Value(monitorKey{}).(*DesktopMonitor)
	if readOnly || monitor == nil || monitor.OnMutation == nil {
		return l.dispatch(ctx, request, body, readOnly)
	}
	// Persist intent before the first frame, outside the transport lock.
	if err := monitor.OnMutation(ctx, true); err != nil {
		return empty, desktopFailure(ctx, l.id, DesktopNotDispatched, err)
	}
	response, err := l.dispatch(ctx, request, body, false)
	if detail, ok := apperror.Details(err); ok && detail.Reason == DesktopOutcomeUnknown {
		return response, err
	}
	if saveErr := monitor.OnMutation(context.WithoutCancel(ctx), false); saveErr != nil {
		return response, desktopFailure(ctx, l.id, DesktopOutcomeUnknown, errors.Join(err, saveErr))
	}
	return response, err
}

var uploadBuffers = sync.Pool{New: func() any { return new([appwire.DesktopChunkSize]byte) }}

// Only a clean EOF may finish a write. UnexpectedEOF from the source must abort it.
func readFrame(ctx context.Context, body io.Reader, buffer []byte) ([]byte, bool, error) {
	var size int
	for size < len(buffer) {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		n, err := body.Read(buffer[size:])
		size += n
		if err == io.EOF {
			return buffer[:size], false, nil
		}
		if err != nil {
			return nil, false, err
		}
	}
	return buffer, true, nil
}

func (l *desktopLink) dispatch(ctx context.Context, request appwire.DesktopRequest, body io.Reader, readOnly bool) (appwire.DesktopResponse, error) {
	var empty appwire.DesktopResponse
	reply := &desktopReply{done: make(chan appwire.DesktopResponse, 1), stream: request.OutputChunks, listing: request.Method == "list.stream"}
	if request.Method == "exec" && reply.stream {
		reply.ready = make(chan struct{}, 1)
	}
	l.mu.Lock()
	if !l.enabled {
		l.mu.Unlock()
		return empty, desktopFailure(ctx, l.id, DesktopPaused, errPaused)
	}
	l.sequence++
	request.ID = l.sequence
	l.pending[request.ID] = reply
	l.mu.Unlock()
	attempted := false
	var failure error
	data := request.Data
	if body != nil {
		buffer := uploadBuffers.Get().(*[appwire.DesktopChunkSize]byte)
		defer uploadBuffers.Put(buffer)
		data = buffer[:]
	}
	for {
		if body == nil {
			n := min(len(data), appwire.DesktopChunkSize)
			request.Data, data = data[:n], data[n:]
			request.More = len(data) != 0
		} else {
			request.Data, request.More, failure = readFrame(ctx, body, data)
			if failure != nil {
				break
			}
		}
		l.mu.Lock()
		if l.pending[request.ID] == nil {
			l.mu.Unlock()
			break
		}
		switch {
		case ctx.Err() != nil:
			failure = ctx.Err()
		case l.ctx.Err() != nil:
			failure = errOffline
		default:
			// Write failure cannot prove that no frame reached the connector.
			attempted = true
			markDesktopAttempt(ctx)
			failure = l.send(request)
		}
		l.mu.Unlock()
		if failure != nil || !request.More {
			break
		}
	}
	var response appwire.DesktopResponse
	stream := tool.NewShellStream(ctx)
	sent := 0
wait:
	for failure == nil {
		select {
		case <-reply.ready:
			// The transport only appends. Publish outside the socket lock.
			l.mu.Lock()
			data := reply.output[sent:]
			sent += len(data)
			l.mu.Unlock()
			_, _ = stream.Write(data)
		case response = <-reply.done:
			failure = reply.interrupted
			break wait
		case <-l.ctx.Done():
			failure = errOffline
		case <-ctx.Done():
			failure = ctx.Err()
		}
	}
	if failure != nil {
		// A final acknowledgement already accepted by the reader wins a
		// simultaneous disconnect. Preserve every accepted byte otherwise.
		l.mu.Lock()
		select {
		case response = <-reply.done:
			failure = reply.interrupted
		default:
			response.Output = string(reply.output)
			if l.pending[request.ID] != nil {
				delete(l.pending, request.ID)
				if attempted && l.ctx.Err() == nil {
					_ = l.send(appwire.DesktopRequest{Method: "cancel", ID: request.ID})
				}
			}
		}
		l.mu.Unlock()
	}
	if reply.ready != nil {
		if sent < len(response.Output) {
			_, _ = stream.Write([]byte(response.Output[sent:]))
		}
		if err := stream.Close(); err != nil {
			response.StreamError = err.Error()
		}
	}
	if failure != nil {
		reason := DesktopOutcomeUnknown
		switch {
		case !attempted && errors.Is(failure, errPaused):
			reason = DesktopPaused
		case !attempted:
			reason = DesktopNotDispatched
		case readOnly:
			reason = DesktopReadIncomplete
		}
		return response, desktopFailure(ctx, l.id, reason, failure)
	}
	if response.OutcomeUnknown {
		return response, desktopFailure(ctx, l.id, DesktopOutcomeUnknown, errors.New(response.Error))
	}
	if response.Code != "" {
		err := errs.New(response.Code, response.Error)
		if reply.incomplete {
			return response, desktopFailure(ctx, l.id, DesktopOutputIncomplete, err)
		}
		return response, err
	}
	return response, nil
}
