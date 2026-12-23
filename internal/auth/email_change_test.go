package auth

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"clara/ent/cloud/auditentry"
	"clara/ent/cloud/emailchange"
	"clara/internal/config"
	store "clara/internal/store/cloud"
	"clara/internal/testutil"
	"clara/internal/testutil/postgresfixture"
)

func TestEmailChange(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		verifyEmailChange(t, store.Config{DataRoot: t.TempDir()})
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		verifyEmailChange(t, store.Config{DataRoot: t.TempDir(), DatabaseURL: postgresfixture.DSN(t)})
	})
}

func verifyEmailChange(t *testing.T, cfg store.Config) {
	t.Helper()
	ctx := t.Context()
	db, err := store.Initialize(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	service := Service{DB: db, Config: config.Env{Registration: true, SecretsConfigKey: testutil.SecretsConfigKey}}
	const (
		oldEmail = "old@example.test"
		newEmail = "new@example.test"
		password = "test account password"
	)
	owner, err := service.Register(ctx, oldEmail, password)
	if err != nil {
		t.Fatal(err)
	}
	issue := func() string {
		t.Helper()
		token, err := service.Issue(ctx, owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		return "Bearer " + token
	}
	authorization, second := issue(), issue()
	verifiedAt := time.Now()
	ref := digest(strings.TrimPrefix(authorization, "Bearer "))
	type mail struct{ to, subject, body string }
	var sent []mail
	var lastAttempt mail
	var sendFailure bool
	mailer := &EmailChanges{auth: service, key: make([]byte, 32), now: func() time.Time { return verifiedAt },
		send: func(_ context.Context, to, subject, body string) error {
			lastAttempt = mail{to, subject, body}
			if sendFailure {
				return errors.New("transient transport failure")
			}
			sent = append(sent, lastAttempt)
			return nil
		},
	}
	if _, err := mailer.Begin(ctx, authorization, newEmail); err == nil || len(sent) != 0 {
		t.Fatalf("starting without recent identity verification: %v", err)
	}
	if err := db.Session.UpdateOneID(ref).SetSecurityVerifiedAt(verifiedAt.UnixMilli()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := mailer.Begin(ctx, authorization, oldEmail); !errors.Is(err, ErrEmailChangeAddress) {
		t.Fatalf("starting for current email: %v", err)
	}
	if _, err := service.Register(ctx, "occupied@example.test", password); err != nil {
		t.Fatal(err)
	}
	if _, err := mailer.Begin(ctx, authorization, "occupied@example.test"); !errors.Is(err, ErrEmailInUse) {
		t.Fatalf("starting for occupied email: %v", err)
	}
	matcher := regexp.MustCompile(`[0-9]{6}`)
	getCode := func() string {
		t.Helper()
		code := matcher.FindString(sent[len(sent)-1].body)
		if code == "" {
			t.Fatal("verification email lacked a six-digit code")
		}
		return code
	}
	sendFailure = true
	if _, err := mailer.Begin(ctx, authorization, newEmail); !errors.Is(err, ErrEmailChangeDelivery) {
		t.Fatalf("failing delivery: %v", err)
	}
	if _, err := mailer.Begin(ctx, authorization, "alternate@example.test"); !errors.Is(err, ErrEmailChangeCooldown) {
		t.Fatalf("failing delivery did not throttle the account: %v", err)
	}
	sendFailure = false
	verifiedAt = verifiedAt.Add(emailCodeRetry)
	first, err := mailer.Begin(ctx, authorization, "  NEW@EXAMPLE.TEST ")
	if err != nil || len(sent) != 1 || sent[0].to != newEmail {
		t.Fatalf("starting change: %v with %d deliveries", err, len(sent))
	}
	code := getCode()
	if sent[0].subject != "Clara 邮箱变更验证码" || !strings.Contains(sent[0].body, code+"，10 分钟内有效") {
		t.Fatalf("default verification message: %+v", sent[0])
	}
	if _, err := mailer.Confirm(ctx, second, first.ID, code); !errors.Is(err, ErrEmailChangeCode) {
		t.Fatalf("confirming from a different session: %v", err)
	}
	bad := "123456"
	if code == bad {
		bad = "654321"
	}
	for range emailCodeGuesses {
		if _, err := mailer.Confirm(ctx, authorization, first.ID, bad); !errors.Is(err, ErrEmailChangeCode) {
			t.Fatalf("confirming with a wrong code: %v", err)
		}
	}
	if _, err := mailer.Confirm(ctx, authorization, first.ID, code); !errors.Is(err, ErrEmailChangeCode) {
		t.Fatalf("code worked after exhausting attempts: %v", err)
	}
	preference, err := db.AccountPreference.Create().SetAccountID(owner.ID).SetLocale("en").Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	verifiedAt = verifiedAt.Add(emailCodeRetry)
	expiring, err := mailer.Begin(ctx, authorization, newEmail)
	if err != nil {
		t.Fatal(err)
	}
	if lastAttempt.subject != "Clara email change verification code" || !strings.Contains(lastAttempt.body, getCode()+". The code is valid for 10 minutes.") {
		t.Fatalf("English verification message: %+v", lastAttempt)
	}
	verifiedAt = verifiedAt.Add(emailCodeTTL)
	if _, err := mailer.Confirm(ctx, authorization, expiring.ID, getCode()); !errors.Is(err, ErrEmailChangeCode) {
		t.Fatalf("expired code worked: %v", err)
	}
	pending, err := mailer.Begin(ctx, authorization, newEmail)
	if err != nil {
		t.Fatal(err)
	}
	code = getCode()
	if _, err := mailer.Confirm(ctx, authorization, expiring.ID, code); !errors.Is(err, ErrEmailChangeCode) {
		t.Fatalf("replaced request remained active: %v", err)
	}
	row, err := db.EmailChange.Get(ctx, pending.ID)
	if err != nil || string(row.CodeDigest) == code {
		t.Fatalf("code was not stored as a digest: %v", err)
	}
	verifiedLogin, err := service.Login(ctx, oldEmail, password)
	if err != nil {
		t.Fatal(err)
	}
	for _, header := range []string{authorization, second} {
		if value, err := service.AuthenticateSession(ctx, header); err != nil || value.Email != oldEmail {
			t.Fatalf("session before address change: %+v, %v", value, err)
		}
	}
	results := make(chan error, 2)
	for range 2 {
		go func() {
			value, err := mailer.Confirm(ctx, authorization, pending.ID, code)
			if err == nil && (value.ID != owner.ID || value.Email != newEmail || !value.Admin) {
				err = errors.New("unexpected account after change")
			}
			results <- err
		}()
	}
	valid := 0
	for range 2 {
		err := <-results
		if err == nil {
			valid++
		} else if !errors.Is(err, ErrEmailChangeCode) {
			t.Fatal(err)
		}
	}
	if valid != 1 {
		t.Fatalf("email change confirmed %d times", valid)
	}
	if _, err := service.Authenticate(ctx, second); !errors.Is(err, ErrCredentials) {
		t.Fatalf("other session remained active: %v", err)
	}
	if _, err := service.AuthenticateSession(ctx, second); !errors.Is(err, ErrCredentials) {
		t.Fatalf("cached session remained active: %v", err)
	}
	if value, err := service.Authenticate(ctx, authorization); err != nil || value.Email != newEmail {
		t.Fatalf("current session did not follow the address change: %v", err)
	}
	if value, err := service.AuthenticateSession(ctx, authorization); err != nil || value.Email != newEmail {
		t.Fatalf("cached profile did not follow the address change: %+v, %v", value, err)
	}
	if _, err := service.Login(ctx, oldEmail, password); !errors.Is(err, ErrCredentials) {
		t.Fatalf("old email remained a password login: %v", err)
	}
	if _, err := service.IssuePasswordSession(ctx, verifiedLogin); !errors.Is(err, ErrCredentials) {
		t.Fatalf("password login begun before the email change issued a session: %v", err)
	}
	if value, err := service.Login(ctx, newEmail, password); err != nil || value.ID != owner.ID {
		t.Fatalf("new email did not work for password login: %v", err)
	}
	if count, err := db.AuditEntry.Query().Where(auditentry.ActionEQ("account.email.change")).Count(ctx); err != nil || count != 1 {
		t.Fatalf("audit entry count = %d, %v", count, err)
	}

	sendFailure = true
	if err := mailer.DeliverNotifications(ctx); !errors.Is(err, ErrEmailChangeDelivery) {
		t.Fatalf("transient old-email notification failure: %v", err)
	}
	if lastAttempt.subject != "Clara account email address changed" || !strings.Contains(lastAttempt.body, "Contact the site administrator") {
		t.Fatalf("English notice: %+v", lastAttempt)
	}
	if err := db.AccountPreference.UpdateOneID(preference.ID).SetLocale("zh-CN").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	sendFailure = false
	deliveries := len(sent)
	if err := mailer.DeliverNotifications(ctx); err != nil || len(sent) != deliveries {
		t.Fatalf("notification retried before its deadline: %v", err)
	}
	verifiedAt = verifiedAt.Add(emailNoticeRetry)
	if err := mailer.DeliverNotifications(ctx); err != nil || len(sent) != deliveries+1 {
		t.Fatalf("queued notification was not retried: %v", err)
	}
	notice := sent[len(sent)-1]
	if notice.subject != "Clara 账号邮箱已变更" || !strings.Contains(notice.body, "请联系站点管理员") {
		t.Fatalf("retried notice did not follow the current locale: %+v", notice)
	}
	if notice.to != oldEmail || strings.Contains(notice.body, newEmail) || strings.Contains(notice.body, code) {
		t.Fatal("old-email notification targeted the wrong address or disclosed the new address or code")
	}
	if err := service.PruneCredentials(ctx, verifiedAt); err != nil {
		t.Fatal(err)
	}
	if exists, err := db.EmailChange.Query().Where(emailchange.AccountIDEQ(owner.ID)).Exist(ctx); err != nil || exists {
		t.Fatalf("consumed change was not pruned: %v", err)
	}
}
