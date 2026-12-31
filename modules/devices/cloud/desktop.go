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
	"clara/internal/selected/account/cloud"
	"clara/internal/selected/settings/cloud"
	"clara/pkg/appwire"
	"clara/pkg/appwire/desktop"
	"clara/pkg/tool/shell"
	"clara/pkg/util/errs"
	"clara/pkg/util/httputil"
	"clara/pkg/util/transferidle"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

var (
	errOffline = errors.New("desktop device is offline")
	errPaused  = errors.New("desktop device is paused")
)

type desktopKey struct{ account, id string }
type finishFrameKey struct{}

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

type desktopLink struct {
	settings    *runtimesettings.Store
	ctx         context.Context
	cancel      context.CancelFunc
	conn        *websocket.Conn
	account     string
	id, session string
	hello       appwire.DesktopHello
	verify      func(context.Context) error
	probe       httputil.IdleProbe

	mu         sync.Mutex
	enabled    bool
	generation uint64
	sequence   uint64
	pending    map[uint64]*desktop.Reply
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
			SetEnabled(enabled).ClearStatusSnapshot().SetStatusCheckedAt(0).Save(ctx)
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
		s.DB.NotifyPage(account, "devices")
		s.monitor.wake()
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
			OnConflictColumns(desktopdevice.FieldAccountID, desktopdevice.FieldDeviceID).SetName(name).SetLastSeenAt(now).
			ClearStatusSnapshot().SetStatusCheckedAt(0).Exec(ctx)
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
	s.DB.NotifyPage(key.account, "devices")
	s.monitor.wake()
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
	s.DB.NotifyPage(key.account, "devices")
	s.monitor.wake()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(link.ctx), s.Settings.Limits().PersistTimeout)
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
	link := &desktopLink{
		settings: s.Settings, ctx: ctx, cancel: cancel, conn: conn, verify: verify,
		account: key.account, id: key.id, session: login.ID, pending: make(map[uint64]*desktop.Reply),
	}
	helloCtx, stop := context.WithTimeout(ctx, s.Settings.Limits().HTTPTimeout)
	err := wsjson.Read(helloCtx, conn, &link.hello)
	stop()
	if err != nil || link.hello.Home == "" {
		return
	}
	conn.SetReadLimit(-1)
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
		if reply := link.pending[response.ID]; reply != nil && reply.Accept(response) {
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
			if !l.probe.Healthy(l.ctx, l.settings.Limits().HTTPTimeout, l.check, l.conn.Ping) {
				l.cancel()
				return
			}
		}
	}
}

// The caller holds mu so a pause cannot be overtaken by another request.
func (l *desktopLink) sendControl(r appwire.DesktopRequest) error {
	ctx, cancel := context.WithTimeout(l.ctx, l.settings.Limits().HTTPTimeout)
	defer cancel()
	return l.send(ctx, r)
}

func (l *desktopLink) send(ctx context.Context, r appwire.DesktopRequest) error {
	if err := wsjson.Write(ctx, l.conn, r); err != nil {
		l.cancel()
		return errOffline
	}
	return nil
}

func (l *desktopLink) setEnabled(enabled bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.enabled != enabled {
		l.generation++
		l.enabled = enabled
	}
	if !enabled {
		for id, reply := range l.pending {
			delete(l.pending, id)
			reply.Interrupt(errPaused)
		}
	}
	_ = l.sendControl(appwire.DesktopRequest{Method: "state", Enabled: enabled})
}

func (l *desktopLink) call(ctx context.Context, request appwire.DesktopRequest) (appwire.DesktopResponse, error) {
	return l.callReader(ctx, request, nil)
}

func (l *desktopLink) callReader(ctx context.Context, request appwire.DesktopRequest, body io.Reader) (appwire.DesktopResponse, error) {
	var empty appwire.DesktopResponse
	if l.ctx.Err() != nil || !l.probe.Begin() {
		return empty, desktopFailure(ctx, l.id, DesktopNotDispatched, errOffline)
	}
	defer l.probe.End()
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

func (l *desktopLink) dispatch(ctx context.Context, request appwire.DesktopRequest, body io.Reader, readOnly bool) (appwire.DesktopResponse, error) {
	var empty appwire.DesktopResponse
	writeCtx := ctx
	var upload *transferidle.Monitor
	if !transferidle.Owned(ctx) && (request.Method == "read" || request.Method == "write") {
		idle := transferidle.Timeout(ctx, l.settings.Limits().HTTPTimeout)
		if request.Method == "read" {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, idle)
			defer cancel()
			writeCtx = ctx
		} else {
			writeCtx, upload = transferidle.Start(ctx, idle)
			defer upload.Stop()
		}
	}
	reply := desktop.NewReply(request)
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
	for frame, err := range desktop.Frames(writeCtx, request, body) {
		if err != nil {
			failure = err
			break
		}
		first := !attempted
		l.mu.Lock()
		if l.pending[request.ID] == nil {
			l.mu.Unlock()
			break
		}
		switch {
		case writeCtx.Err() != nil:
			failure = context.Cause(writeCtx)
		case l.ctx.Err() != nil:
			failure = errOffline
		default:
			// Write failure cannot prove that no frame reached the connector.
			attempted = true
			markDesktopAttempt(ctx)
			if ctx.Value(finishFrameKey{}) != nil {
				// Canceling a request must not abort a write on the shared socket.
				// Finish this frame and send a request-scoped cancel below.
				failure = l.sendControl(frame)
			} else {
				failure = l.send(writeCtx, frame)
			}
			if failure == nil && upload != nil && len(frame.Data) > 0 {
				upload.Progress()
			}
		}
		l.mu.Unlock()
		if failure != nil {
			break
		}
		if first {
			dir, _ := ctx.Value(desktopWorkdirKey{}).(string)
			recordActivity(ctx, l.account, "desktop", l.id, dir)
		}
	}
	if upload != nil {
		// Waiting for the filesystem commit is not part of sending file bytes.
		if err := context.Cause(writeCtx); err != nil {
			failure = err
		}
		upload.Stop()
	}
	var response appwire.DesktopResponse
	stream := shell.NewStream(ctx)
	sent := 0
wait:
	for failure == nil {
		select {
		case <-reply.Ready():
			// The transport only appends. Publish outside the socket lock.
			l.mu.Lock()
			data := reply.Output()[sent:]
			sent += len(data)
			l.mu.Unlock()
			_, _ = stream.Write(data)
		case response = <-reply.Done():
			failure = reply.Interrupted()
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
		case response = <-reply.Done():
			failure = reply.Interrupted()
		default:
			response.Output = string(reply.Output())
			if l.pending[request.ID] != nil {
				delete(l.pending, request.ID)
				if attempted && l.ctx.Err() == nil {
					_ = l.sendControl(appwire.DesktopRequest{Method: "cancel", ID: request.ID})
				}
			}
		}
		l.mu.Unlock()
	}
	if reply.Ready() != nil {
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
		if reply.Incomplete() {
			return response, desktopFailure(ctx, l.id, DesktopOutputIncomplete, err)
		}
		return response, err
	}
	return response, nil
}
