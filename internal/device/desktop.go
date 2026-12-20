package device

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"
	"time"
	"unicode/utf8"

	"clara/internal/apperror"
	"clara/internal/auth"
	"clara/internal/db/ent"
	"clara/internal/db/ent/account"
	"clara/internal/db/ent/desktopdevice"
	"clara/internal/db/ent/session"
	"clara/pkg/appwire"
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
	done   chan appwire.DesktopResponse
	stream bool
	output []byte
}

// accept is called under desktopLink.mu. The final offset also detects a
// missing last chunk even when the command itself returned exit code zero.
func (r *desktopReply) accept(frame appwire.DesktopResponse) bool {
	if r.stream {
		if frame.Offset != int64(len(r.output)) || frame.More && len(frame.Data) == 0 {
			frame.Code, frame.Error = errs.CodeInternal, "Incomplete desktop command output (stream offset mismatch)."
		} else if frame.More && frame.Code == "" {
			r.output = append(r.output, frame.Data...)
			return false
		}
		frame.Output = string(r.output)
	}
	r.done <- frame
	return true
}

type desktopLink struct {
	ctx     context.Context
	cancel  context.CancelFunc
	conn    *websocket.Conn
	session string
	hello   appwire.DesktopHello
	verify  func(context.Context) error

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
	link := &desktopLink{ctx: ctx, cancel: cancel, conn: conn, session: login.ID, verify: verify, pending: make(map[uint64]*desktopReply)}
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
			reply.done <- appwire.DesktopResponse{Output: string(reply.output), Code: errs.CodeCancelled, Error: errPaused.Error()}
		}
	}
	_ = l.send(appwire.DesktopRequest{Method: "state", Enabled: enabled})
}

func (l *desktopLink) call(ctx context.Context, request appwire.DesktopRequest) (appwire.DesktopResponse, error) {
	var empty appwire.DesktopResponse
	if l.ctx.Err() != nil {
		return empty, errOffline
	}
	if err := l.check(ctx); err != nil {
		return empty, err
	}
	reply := &desktopReply{done: make(chan appwire.DesktopResponse, 1), stream: request.OutputChunks}
	l.mu.Lock()
	if !l.enabled {
		l.mu.Unlock()
		return empty, errPaused
	}
	l.sequence++
	request.ID = l.sequence
	l.pending[request.ID] = reply
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.pending[request.ID] != nil {
			delete(l.pending, request.ID)
			_ = l.send(appwire.DesktopRequest{Method: "cancel", ID: request.ID})
		}
	}()

	data := request.Data
	for {
		n := min(len(data), appwire.DesktopChunkSize)
		request.Data, data = data[:n], data[n:]
		request.More = len(data) != 0
		l.mu.Lock()
		if l.pending[request.ID] == nil {
			l.mu.Unlock()
			break
		}
		err := ctx.Err()
		if err == nil {
			err = l.send(request)
		}
		l.mu.Unlock()
		if err != nil {
			return empty, err
		}
		if !request.More {
			break
		}
	}
	select {
	case response := <-reply.done:
		if response.Code != "" {
			return response, errs.New(response.Code, response.Error)
		}
		return response, nil
	case <-l.ctx.Done():
		l.mu.Lock()
		empty.Output = string(reply.output)
		l.mu.Unlock()
		return empty, errOffline
	case <-ctx.Done():
		return empty, ctx.Err()
	}
}
