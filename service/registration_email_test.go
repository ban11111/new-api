package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func registrationTestNodes(t *testing.T) (RegistrationMail, RegistrationMail) {
	t.Helper()
	dsn, cacheURL := os.Getenv("TEST_POSTGRES_DSN"), os.Getenv("TEST_REGISTRATION_REDIS")
	if dsn == "" || cacheURL == "" {
		t.Skip("requires isolated TEST_POSTGRES_DSN and TEST_REGISTRATION_REDIS")
	}
	cfg, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	schema := clause.Table{Name: "registration_" + strings.ReplaceAll(uuid.NewString(), "-", "")}
	cfg.RuntimeParams["search_path"] = schema.Name
	pool := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.Exec("CREATE SCHEMA ?", schema).Error)
	t.Cleanup(func() { require.NoError(t, db.Exec("DROP SCHEMA ? CASCADE", schema).Error) })
	require.NoError(t, db.AutoMigrate(&model.AuthFlow{}, &model.User{}, &model.ExternalIdentityClaim{}, &model.TwoFA{}, &model.PasskeyCredential{}))
	var version string
	require.NoError(t, db.Raw("SHOW server_version").Scan(&version).Error)
	t.Logf("PostgreSQL %s", version)
	oldDB, oldMain, secret, session := model.DB, common.MainDatabaseType(), common.CryptoSecret, common.SessionSecret
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseTypePostgreSQL)
	common.CryptoSecret, common.SessionSecret = uuid.NewString(), uuid.NewString()
	t.Cleanup(func() {
		model.DB = oldDB
		common.SetMainDatabaseType(oldMain)
		common.CryptoSecret, common.SessionSecret = secret, session
	})
	var nodes [2]RegistrationMail
	for i := range nodes {
		opts, err := redis.ParseURL(cacheURL)
		require.NoError(t, err)
		client := redis.NewClient(opts)
		t.Cleanup(func() { require.NoError(t, client.Close()) })
		require.NoError(t, client.Ping(t.Context()).Err())
		nodes[i].Redis = client
		nodes[i].Resend = RegistrationMailChannel{DailyLimit: 100, MonthlyLimit: 3000}
	}
	return nodes[0], nodes[1]
}

func TestRegistrationEmailConsumption(t *testing.T) {
	a, b := registrationTestNodes(t)
	ctx := t.Context()
	ip := netip.MustParseAddr("192.0.2.4")
	var sent atomic.Int32
	var code string
	a.Resend.Send = func(_ context.Context, id uuid.UUID, _, to, html string) (common.EmailDeliveryStatus, error) {
		sent.Add(1)
		assert.NotEqual(t, uuid.Nil, id)
		assert.Equal(t, "reader@example.org", to)
		code = regexp.MustCompile(`[0-9]{8}`).FindString(html)
		return common.EmailAccepted, nil
	}
	b.Resend = a.Resend
	const email = "reader@example.org"
	token, err := a.Start(ctx, "Reader@Example.org", ip, "en")
	require.NoError(t, err)
	require.Len(t, code, 8)
	_, err = b.Start(ctx, email, ip, "en")
	require.ErrorIs(t, err, ErrRegistrationMailLimited)
	assert.EqualValues(t, 1, sent.Load())
	var flow model.AuthFlow
	require.NoError(t, model.DB.First(&flow).Error)
	assert.NotContains(t, flow.Payload, token)
	assert.NotContains(t, flow.Payload, `"`+code+`"`)
	assert.NotContains(t, flow.Payload, email)
	create := func(tx *gorm.DB, verified string) error {
		user := model.User{Username: "regtest", Email: verified}
		return user.InsertWithTx(tx, 0)
	}
	require.ErrorIs(t, b.Confirm(ctx, email, ip, "another-session", code, create), model.ErrAuthFlowInvalid)
	require.ErrorIs(t, b.Confirm(ctx, "different@example.org", ip, token, code, create), model.ErrAuthFlowInvalid)
	_, err = model.ConsumeAuthFlow(token, model.AuthFlowMatch{Purpose: model.AuthFlowPurposeEmailBinding})
	require.ErrorIs(t, err, model.ErrAuthFlowInvalid)
	failed := errors.New("aborted business transaction")
	err = b.Confirm(ctx, email, ip, token, code, func(tx *gorm.DB, address string) error {
		if err := create(tx, address); err != nil {
			return err
		}
		return failed
	})
	require.ErrorIs(t, err, failed)
	count, err := model.CountUsersByEmail(email)
	require.NoError(t, err)
	require.Zero(t, count)
	var wg sync.WaitGroup
	results := make([]error, 2)
	start := make(chan struct{})
	for i, node := range []RegistrationMail{a, b} {
		wg.Go(func() {
			<-start
			results[i] = node.Confirm(ctx, email, ip, token, code, create)
		})
	}
	close(start)
	wg.Wait()
	assert.ElementsMatch(t, []error{nil, model.ErrAuthFlowInvalid}, results)
	count, err = model.CountUsersByEmail(email)
	require.NoError(t, err)
	assert.EqualValues(t, 1, count)
	require.ErrorIs(t, a.Confirm(ctx, email, ip, token, code, create), model.ErrAuthFlowInvalid)

	// Proving ownership of an already claimed email must not create or bind
	// another account. The same proof must not work again later.
	require.NoError(t, model.DB.Model(&flow).Update("created_at", time.Now().Add(-2*time.Minute)).Error)
	conflict, err := model.ReserveRegistrationEmail(ctx, email)
	require.NoError(t, err)
	require.ErrorIs(t, b.Confirm(ctx, email, ip, conflict.Token, conflict.Code, create), model.ErrEmailAlreadyTaken)
	require.ErrorIs(t, a.Confirm(ctx, email, ip, conflict.Token, conflict.Code, create), model.ErrAuthFlowInvalid)
}

func TestRegistrationEmailResendExpiryAndAttempts(t *testing.T) {
	a, b := registrationTestNodes(t)
	ctx := t.Context()
	ip := netip.MustParseAddr("192.0.2.5")
	const email = "resend@example.org"
	create := func(tx *gorm.DB, verified string) error {
		user := model.User{Username: "valid", Email: verified}
		return user.InsertWithTx(tx, 0)
	}
	original, err := model.ReserveRegistrationEmail(ctx, email)
	require.NoError(t, err)
	_, err = model.ReserveRegistrationEmail(ctx, email)
	require.Error(t, err, "the database also enforces the cooldown")
	require.NoError(t, model.DB.Model(&model.AuthFlow{}).Where("consumed_at IS NULL").Update("created_at", time.Now().Add(-2*time.Minute)).Error)
	current, err := model.ReserveRegistrationEmail(ctx, email)
	require.NoError(t, err)
	require.NoError(t, model.RecordRegistrationDelivery(ctx, original, common.EmailRejected, "", ""))
	require.ErrorIs(t, b.Confirm(ctx, email, ip, original.Token, original.Code, create), model.ErrAuthFlowInvalid)
	for i := range 5 {
		node := []RegistrationMail{a, b}[i%2]
		require.ErrorIs(t, node.Confirm(ctx, email, ip, current.Token, "invalid!", create), model.ErrAuthFlowInvalid)
	}
	require.NoError(t, model.RecordRegistrationDelivery(ctx, current, common.EmailAccepted, "", ""))
	require.ErrorIs(t, b.Confirm(ctx, email, ip, current.Token, current.Code, create), model.ErrAuthFlowInvalid)
	require.NoError(t, model.DB.Model(&model.AuthFlow{}).Where("consumed_at IS NULL").Update("created_at", time.Now().Add(-2*time.Minute)).Error)
	next, err := model.ReserveRegistrationEmail(ctx, email)
	require.NoError(t, err)
	for range 3 {
		require.ErrorIs(t, a.Confirm(ctx, email, ip, next.Token, "invalid!", create), model.ErrAuthFlowInvalid)
	}
	require.ErrorIs(t, b.Confirm(ctx, email, ip, next.Token, next.Code, create), ErrRegistrationMailLimited)
	expired, err := model.ReserveRegistrationEmail(ctx, "expired@example.org")
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.AuthFlow{}).Where("consumed_at IS NULL").Update("expires_at", time.Now().Add(-time.Minute)).Error)
	require.ErrorIs(t, a.Confirm(ctx, "expired@example.org", ip, expired.Token, expired.Code, create), model.ErrAuthFlowInvalid)
	var count int64
	require.NoError(t, model.DB.Model(&model.User{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestRegistrationEmailFallbackAndOutage(t *testing.T) {
	a, b := registrationTestNodes(t)
	ctx := t.Context()
	ip := netip.MustParseAddr("192.0.2.6")
	for _, tc := range []struct {
		name                          string
		primary                       common.EmailDeliveryStatus
		backup, expectBackup, success bool
	}{
		{"off", common.EmailQuotaExceeded, false, false, false},
		{"quota", common.EmailQuotaExceeded, true, true, true},
		{"timeout", common.EmailSubmissionUnknown, true, false, true},
		{"rejected", common.EmailRejected, true, false, false},
		{"accepted", common.EmailAccepted, true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var first, second int
			var delivery uuid.UUID
			var message string
			node := a
			node.Resend.Send = func(_ context.Context, id uuid.UUID, _, _, content string) (common.EmailDeliveryStatus, error) {
				first++
				delivery, message = id, content
				if tc.primary != common.EmailAccepted {
					return tc.primary, errors.New("provider failure")
				}
				return tc.primary, nil
			}
			if tc.backup {
				node.Backup = RegistrationMailChannel{DailyLimit: 10, MonthlyLimit: 200, Send: func(_ context.Context, id uuid.UUID, _, _, content string) (common.EmailDeliveryStatus, error) {
					second++
					assert.Equal(t, delivery, id)
					assert.Equal(t, message, content)
					return common.EmailAccepted, nil
				}}
			}
			email := tc.name + "@example.org"
			token, err := node.Start(ctx, email, ip, "en")
			if tc.success {
				require.NoError(t, err)
				require.NotEmpty(t, token)
			} else {
				require.ErrorIs(t, err, ErrRegistrationMailUnavailable)
				require.Empty(t, token)
			}
			assert.Equal(t, 1, first)
			assert.Equal(t, tc.expectBackup, second == 1)
			assert.LessOrEqual(t, second, 1)
			if tc.name == "timeout" {
				code := regexp.MustCompile(`[0-9]{8}`).FindString(message)
				require.NoError(t, b.Confirm(ctx, email, ip, token, code, func(tx *gorm.DB, verified string) error {
					user := model.User{Username: "late", Email: verified}
					return user.InsertWithTx(tx, 0)
				}))
			}
		})
	}
	b.Resend.Send = func(context.Context, uuid.UUID, string, string, string) (common.EmailDeliveryStatus, error) {
		t.Fatal("a shared limit or Redis failure must prevent dispatch")
		return common.EmailAccepted, nil
	}
	b.Resend.DailyLimit = 5
	_, err := b.Start(ctx, "budget@example.org", ip, "en")
	require.ErrorIs(t, err, ErrRegistrationMailUnavailable)
	backupCalls := 0
	// The quota subtest already used one shared backup slot.
	b.Backup = RegistrationMailChannel{DailyLimit: 2, MonthlyLimit: 2, Send: func(_ context.Context, _ uuid.UUID, _, to, _ string) (common.EmailDeliveryStatus, error) {
		backupCalls++
		assert.Equal(t, "overflow@example.org", to)
		return common.EmailAccepted, nil
	}}
	token, err := b.Start(ctx, "overflow@example.org", ip, "en")
	require.NoError(t, err)
	require.NotEmpty(t, token)
	a.Resend, a.Backup = b.Resend, b.Backup
	_, err = a.Start(ctx, "exhausted@example.org", ip, "en")
	require.ErrorIs(t, err, ErrRegistrationMailUnavailable)
	assert.Equal(t, 1, backupCalls)
	unavailable := redis.NewClient(b.Redis.Options())
	require.NoError(t, unavailable.Close())
	b.Redis = unavailable
	_, err = b.Start(ctx, "closed@example.org", ip, "en")
	require.ErrorIs(t, err, ErrRegistrationMailUnavailable)
	require.ErrorIs(t, b.Confirm(ctx, "closed@example.org", ip, "token", "code", nil), ErrRegistrationMailUnavailable)
	b.Redis = nil
	_, err = b.Start(ctx, "offline@example.org", ip, "en")
	require.ErrorIs(t, err, ErrRegistrationMailUnavailable)
	require.ErrorIs(t, b.Confirm(ctx, "offline@example.org", ip, "token", "code", nil), ErrRegistrationMailUnavailable)
}

func TestRegistrationEmailPasswordAndRecovery(t *testing.T) {
	a, b := registrationTestNodes(t)
	ctx := t.Context()
	ip := netip.MustParseAddr("192.0.2.7")
	const address = "long-account-username@example.org"
	const first = "a first passphrase"
	const next = "a changed passphrase"
	letter, err := model.ReserveRegistrationEmail(ctx, address)
	require.NoError(t, err)
	for _, bad := range []string{"", strings.Repeat("x", 14), strings.Repeat(" ", 15), strings.Repeat("界", 129)} {
		_, err = model.CreateEmailAccount(model.DB, address, bad, 0)
		require.ErrorIs(t, err, common.ErrAccountPasswordLength)
	}
	var account *model.User
	require.NoError(t, b.Confirm(ctx, address, ip, letter.Token, letter.Code, func(tx *gorm.DB, email string) error {
		var err error
		account, err = model.CreateEmailAccount(tx, email, first, 0)
		return err
	}))
	assert.Equal(t, address, account.Username)
	assert.Empty(t, account.DisplayName)
	assert.NoError(t, common.Validate.StructExcept(account, "Password"))
	assert.Equal(t, common.RoleCommonUser, account.Role)
	user, err := model.EmailPasswordLogin(strings.ToUpper(address), first)
	require.NoError(t, err)
	assert.Equal(t, account.Id, user.Id)
	assert.True(t, strings.HasPrefix(user.Password, "$argon2id$"))
	assert.Equal(t, address, user.Username)
	_, err = model.EmailPasswordLogin("long-account-username", first)
	require.ErrorIs(t, err, model.ErrInvalidCredentials)
	require.Zero(t, model.EmailRecoveryTarget("unknown@example.org").Identity.UserID)
	target := model.EmailRecoveryTarget(address)
	require.Equal(t, user.Id, target.Identity.UserID)
	reset, err := model.ReserveEmailCode(ctx, address, target)
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.TwoFA{UserId: user.Id, IsEnabled: true, Secret: "unused"}).Error)
	var proved bool
	change := func(tx *gorm.DB, _ string) error {
		return model.ResetVerifiedPassword(tx, user.Id, next, func() error {
			if !proved {
				return model.ErrRecoveryFactor
			}
			return nil
		})
	}
	require.ErrorIs(t, a.Confirm(ctx, address, ip, reset.Token, reset.Code, change), model.ErrAuthFlowInvalid)
	require.ErrorIs(t, b.ConfirmFor(ctx, target, address, ip, reset.Token, reset.Code, change), model.ErrRecoveryFactor)
	_, err = model.EmailPasswordLogin(address, first)
	require.NoError(t, err)
	proved = true
	require.NoError(t, a.ConfirmFor(ctx, target, address, ip, reset.Token, reset.Code, change))
	require.ErrorIs(t, b.ConfirmFor(ctx, target, address, ip, reset.Token, reset.Code, change), model.ErrAuthFlowInvalid)
	_, err = model.EmailPasswordLogin(address, first)
	require.ErrorIs(t, err, model.ErrInvalidCredentials)
	updated, err := model.EmailPasswordLogin(address, next)
	require.NoError(t, err)
	assert.Greater(t, updated.AuthVersion, user.AuthVersion)
	require.NoError(t, model.DB.Model(&model.AuthFlow{}).Where("intent = ?", model.EmailPassword).Update("created_at", time.Now().Add(-2*time.Minute)).Error)
	stale, err := model.ReserveEmailCode(ctx, address, target)
	require.NoError(t, err)
	require.ErrorIs(t, b.ConfirmFor(ctx, target, address, ip, stale.Token, stale.Code, change), model.ErrAuthFlowInvalid)
	require.NoError(t, model.DB.Model(user).Update("role", common.RoleAdminUser).Error)
	assert.Zero(t, model.EmailRecoveryTarget(address).Identity.UserID)
	require.NoError(t, model.DB.Model(user).Updates(map[string]any{"role": common.RoleCommonUser, "email": "edited@example.org"}).Error)
	assert.Zero(t, model.EmailRecoveryTarget("edited@example.org").Identity.UserID)
	_, err = model.EmailPasswordLogin("edited@example.org", next)
	require.ErrorIs(t, err, model.ErrInvalidCredentials)
}

func TestRegistrationEmailReservedRecoveryBudget(t *testing.T) {
	a, b := registrationTestNodes(t)
	sent := 0
	channel := RegistrationMailChannel{DailyLimit: 2, MonthlyLimit: 2, SignupDaily: 1, SignupMonthly: 1,
		Send: func(context.Context, uuid.UUID, string, string, string) (common.EmailDeliveryStatus, error) {
			sent++
			return common.EmailAccepted, nil
		}}
	submit := func(node RegistrationMail, intent string) error {
		_, err := node.submit(t.Context(), intent, "resend", channel, uuid.New(), "subject", "sample@example.org", "message")
		return err
	}
	require.NoError(t, submit(a, model.EmailSignup))
	require.ErrorIs(t, submit(b, model.EmailSignup), ErrRegistrationMailLimited)
	require.NoError(t, submit(b, model.EmailPassword))
	require.ErrorIs(t, submit(a, model.EmailPassword), ErrRegistrationMailLimited)
	assert.Equal(t, 2, sent)
}
func TestRegistrationEmailHostedOwnership(t *testing.T) {
	registrationTestNodes(t)
	dir := t.TempDir()
	t.Setenv("EMAIL_AUTH_DIR", dir)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "registration.open"), nil, 0600))
	oldLogin, oldReg, oldPass := common.PasswordLoginEnabled, common.RegisterEnabled, common.PasswordRegisterEnabled
	common.PasswordLoginEnabled, common.RegisterEnabled, common.PasswordRegisterEnabled = true, true, true
	t.Cleanup(func() {
		common.PasswordLoginEnabled, common.RegisterEnabled, common.PasswordRegisterEnabled = oldLogin, oldReg, oldPass
	})
	for _, tc := range []struct{ slug, subject string }{
		{"github", "654321"},
		{"microsoft", strings.Repeat("a", 64)},
		{"telegram-login", strings.Repeat("a", 64)},
	} {
		slug, subject := tc.slug, tc.subject
		t.Run(slug, func(t *testing.T) {
			var wg sync.WaitGroup
			var created, rejected atomic.Int32
			addresses := []string{"one" + slug + "@example.org", "two" + slug + "@example.org"}
			for _, address := range addresses {
				token, pending, err := model.CreateAuthFlow(model.AuthFlowCreate{Purpose: model.HostedSignupPurpose, Provider: slug, Intent: model.EmailSignup, Payload: "{}", ExpiresAt: time.Now().Add(time.Minute)})
				require.NoError(t, err)
				wg.Go(func() {
					err := model.DB.Transaction(func(tx *gorm.DB) error {
						_, err := model.CreateHostedAccount(tx, token, pending, subject, address, "", 0)
						return err
					})
					switch {
					case err == nil:
						created.Add(1)
					case errors.Is(err, model.ErrExternalIdentityAlreadyClaimed):
						rejected.Add(1)
					default:
						assert.NoError(t, err)
					}
				})
			}
			wg.Wait()
			require.Equal(t, int32(1), created.Load())
			assert.Equal(t, int32(1), rejected.Load())
			var count int64
			require.NoError(t, model.DB.Model(&model.User{}).Where("email IN ?", addresses).Count(&count).Error)
			assert.Equal(t, int64(1), count)
			owner, err := model.HostedAccount(slug, subject, model.AuthFlowIntentLogin)
			require.NoError(t, err)
			require.NotNil(t, owner)
			assert.Equal(t, owner.Email, owner.Username)
			assert.Empty(t, owner.Password)
			if slug == "github" {
				assert.ErrorIs(t, owner.ClearBinding("github"), model.ErrLastLoginMethod)
			} else {
				stored, err := model.HostedDigestBindings(model.DB, owner.Id)
				require.NoError(t, err)
				assert.Equal(t, map[string]string{slug: subject}, stored)
				profile, err := model.GetSelfUserById(owner.Id)
				require.NoError(t, err)
				assert.Equal(t, slug == "microsoft", profile.MicrosoftBound)
				assert.Equal(t, slug == "telegram-login", profile.TelegramLoginBound)
				assert.Empty(t, profile.TelegramId)
			}
			_, err = model.EmailPasswordLogin(owner.Email, "")
			assert.ErrorIs(t, err, model.ErrInvalidCredentials)
			other, err := model.HostedAccount("oidc", subject, model.AuthFlowIntentLogin)
			require.NoError(t, err)
			assert.Nil(t, other)

			require.NoError(t, model.DB.Model(owner).Update("role", common.RoleAdminUser).Error)
			_, err = model.HostedAccount(slug, subject, model.AuthFlowIntentVerify)
			assert.ErrorIs(t, err, model.ErrAccountBindingChanged)
			admin, err := model.HostedAccount(slug, subject, model.AuthFlowIntentLogin)
			if slug != "github" {
				assert.ErrorIs(t, err, model.ErrAccountBindingChanged)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, admin)
			assert.Equal(t, owner.Id, admin.Id)
			assert.Equal(t, common.RoleAdminUser, admin.Role)
			require.NoError(t, model.DB.Create(&model.TwoFA{UserId: admin.Id, IsEnabled: true}).Error)
			challenge, err := StartLoginVerification(admin, "oauth:github", nil)
			require.NoError(t, err)
			require.NotNil(t, challenge)
			assert.True(t, challenge.RequireVerification)

			for _, change := range []map[string]any{
				{"role": common.RoleRootUser},
				{"role": common.RoleAdminUser, "status": common.UserStatusDisabled},
				{"status": common.UserStatusEnabled, "github_id": "123456"},
			} {
				require.NoError(t, model.DB.Model(owner).Updates(change).Error)
				_, err = model.HostedAccount(slug, subject, model.AuthFlowIntentLogin)
				assert.ErrorIs(t, err, model.ErrAccountBindingChanged, "%v", change)
			}
		})
	}
}

func TestRegistrationEmailUsernameMigration(t *testing.T) {
	registrationTestNodes(t)
	for i, row := range []struct{ name, email, claim, nick string }{
		{"u_abcdefghijklmnop", "first@example.org", "first@example.org", "u_abcdefghijklmnop"},
		{"u_abcdefghijklmno2", "other@example.org", "other@example.org", "My nickname"},
		{"u_abcdefghijklmno3", "taken@example.org", "taken@example.org", ""},
		{"taken@example.org", "", "", ""},
		{"u_abcdefghijklmno4", "changed@example.org", "old@example.org", ""},
		{"u_abcdefghijklmno5", "unverified@example.org", "", ""},
		{"custom", "custom@example.org", "custom@example.org", ""},
	} {
		u := model.User{Id: i + 1, AffCode: row.name, Username: row.name, Email: row.email, DisplayName: row.nick, Role: common.RoleCommonUser}
		require.NoError(t, model.DB.Create(&u).Error)
		if row.claim != "" {
			require.NoError(t, model.ClaimVerifiedEmail(model.DB, u.Id, row.claim))
		}
	}
	for _, want := range [][]int{{1, 2}, nil} {
		require.NoError(t, model.DB.Transaction(func(tx *gorm.DB) error {
			ids, err := model.MigrateEmailUsernames(tx)
			assert.Equal(t, want, ids)
			return err
		}))
	}
	var users []model.User
	require.NoError(t, model.DB.Order("id").Find(&users).Error)
	require.Len(t, users, 7)
	assert.Equal(t, "first@example.org", users[0].Username)
	assert.Empty(t, users[0].DisplayName)
	assert.Equal(t, "other@example.org", users[1].Username)
	assert.Equal(t, "My nickname", users[1].DisplayName)
	assert.Equal(t, "u_abcdefghijklmno3", users[2].Username)
	assert.Equal(t, "u_abcdefghijklmno4", users[4].Username)
	assert.Equal(t, "u_abcdefghijklmno5", users[5].Username)
	assert.Equal(t, "custom", users[6].Username)
	_, err := model.CreateEmailAccount(model.DB, "TAKEN@example.org", "long enough password", 0)
	require.ErrorIs(t, err, model.ErrEmailAlreadyTaken)
	assert.Error(t, common.Validate.StructExcept(&model.User{Username: strings.Repeat("x", 21)}, "Password"))
}

type accountMailTransport func(*http.Request) (*http.Response, error)

func (f accountMailTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestRegistrationEmailBrevo(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("EMAIL_AUTH_DIR", dir)
	t.Setenv("EMAIL_AUTH_FROM", "primary@example.org")
	t.Setenv("EMAIL_AUTH_BREVO_FROM", "Test <backup@notify.example.org>")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "resend-key"), []byte("primary-test"), 0600))
	oldRedis, enabled, secure, client := common.RDB, common.RedisEnabled, common.SessionCookieSecure, brevoClient
	t.Cleanup(func() {
		common.RDB, common.RedisEnabled, common.SessionCookieSecure, brevoClient = oldRedis, enabled, secure, client
	})
	common.RDB, common.RedisEnabled, common.SessionCookieSecure = &redis.Client{}, true, true
	mailer, err := EmailAccountMailer()
	require.NoError(t, err)
	require.Nil(t, mailer.Backup.Send)
	require.NotNil(t, mailer.Resend.Send)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "brevo-key"), []byte("backup-test\n"), 0600))
	for _, tc := range []struct {
		code int
		body string
		want common.EmailDeliveryStatus
	}{
		{201, `{"messageId":"accepted"}`, common.EmailAccepted},
		{201, `{}`, common.EmailSubmissionUnknown},
		{401, "backup-test", common.EmailRejected},
		{429, "limit", common.EmailRejected},
		{400, `{"code":"not_enough_credits"}`, common.EmailQuotaExceeded},
		{402, `{"code":"not_enough_credits"}`, common.EmailQuotaExceeded},
		{402, `{"code":"payment_required"}`, common.EmailRejected},
		{503, "unavailable", common.EmailSubmissionUnknown},
		{0, "timeout", common.EmailSubmissionUnknown},
	} {
		c := *client
		c.Transport = accountMailTransport(func(req *http.Request) (*http.Response, error) {
			assert.Equal(t, "https://api.brevo.com/v3/smtp/email", req.URL.String())
			assert.Equal(t, http.MethodPost, req.Method)
			assert.Equal(t, "backup-test", req.Header.Get("api-key"))
			body, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			assert.JSONEq(t, `{"sender":{"name":"Test","email":"backup@notify.example.org"},"to":[{"email":"user@example.org"}],"subject":"subject","htmlContent":"body"}`, string(body))
			if tc.code == 0 {
				return nil, context.DeadlineExceeded
			}
			return &http.Response{StatusCode: tc.code, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		})
		brevoClient = &c
		mailer, err = EmailAccountMailer()
		require.NoError(t, err)
		require.NotNil(t, mailer.Backup.Send)
		got, err := mailer.Backup.Send(t.Context(), uuid.New(), "subject", "user@example.org", "body")
		assert.Equal(t, tc.want, got)
		if tc.want == common.EmailAccepted {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, ErrRegistrationMailUnavailable)
		}
	}
}

func TestRegistrationEmailIdleMaintenance(t *testing.T) {
	a, b := registrationTestNodes(t)
	require.NoError(t, i18n.Init())
	now := time.Now().In(mailZone)
	check := time.Date(now.Year(), now.Month(), now.Day(), 10, 0, 0, 0, mailZone)
	cfg := mailMaintenanceConfig{To: "recipient@example.org", Language: "zh-CN",
		ResendInitial: check.AddDate(0, 0, -25).Unix(), BrevoInitial: check.AddDate(0, 0, -83).Unix() + 1}
	var sent atomic.Int32
	a.Resend.activityKey = "mail:resend:" + uuid.NewString()
	a.Resend.Send = func(_ context.Context, _ uuid.UUID, subject, to, body string) (common.EmailDeliveryStatus, error) {
		assert.Equal(t, cfg.To, to)
		assert.Contains(t, subject, "Resend")
		assert.Contains(t, body, "25 天")
		sent.Add(1)
		return common.EmailAccepted, nil
	}
	a.Backup = RegistrationMailChannel{activityKey: "mail:brevo:" + uuid.NewString(), DailyLimit: 10, MonthlyLimit: 10,
		Send: func(_ context.Context, _ uuid.UUID, subject, to, body string) (common.EmailDeliveryStatus, error) {
			assert.Contains(t, subject, "Brevo")
			assert.Contains(t, body, "83 天")
			sent.Add(10)
			return common.EmailAccepted, nil
		}}
	b.Resend, b.Backup = a.Resend, a.Backup
	require.NoError(t, a.maintainMail(t.Context(), cfg, check.Add(-time.Second)))
	assert.Zero(t, sent.Load())
	var wg sync.WaitGroup
	for _, node := range []RegistrationMail{a, b} {
		wg.Go(func() { assert.NoError(t, node.maintainMail(t.Context(), cfg, check)) })
	}
	wg.Wait()
	assert.Equal(t, int32(1), sent.Load())
	require.NoError(t, b.maintainMail(t.Context(), cfg, check.AddDate(0, 0, 1)))
	assert.Equal(t, int32(11), sent.Load())
	require.NoError(t, a.maintainMail(t.Context(), cfg, check.AddDate(0, 0, 2)))
	assert.Equal(t, int32(11), sent.Load())
	// A normal user delivery on the other gateway postpones a due probe.
	a.Resend.activityKey = "mail:other:" + uuid.NewString()
	b.Resend = a.Resend
	b.Resend.Send = func(context.Context, uuid.UUID, string, string, string) (common.EmailDeliveryStatus, error) {
		return common.EmailAccepted, nil
	}
	_, err := b.submit(t.Context(), model.EmailSignup, "resend", b.Resend, uuid.New(), "subject", "user@example.org", "body")
	require.NoError(t, err)
	require.NoError(t, a.maintainMail(t.Context(), cfg, check))
	assert.Equal(t, int32(11), sent.Load())
}

func TestRegistrationEmailExpiryReminder(t *testing.T) {
	a, b := registrationTestNodes(t)
	require.NoError(t, i18n.Init())
	now := time.Date(2027, 11, 19, 10, 0, 0, 0, mailZone)
	cfg := mailMaintenanceConfig{To: "recipient@example.org", Language: "zh-CN", BrevoExpires: "2027-12-19"}
	var primary, backup int
	a.Resend.activityKey = "mail:resend:" + uuid.NewString()
	a.Resend.Send = func(_ context.Context, _ uuid.UUID, subject, to, body string) (common.EmailDeliveryStatus, error) {
		primary++
		assert.Equal(t, cfg.To, to)
		assert.Contains(t, subject, "更换 Brevo")
		assert.Contains(t, body, cfg.BrevoExpires)
		return common.EmailQuotaExceeded, errors.New("quota")
	}
	a.Backup = RegistrationMailChannel{activityKey: "mail:brevo:" + uuid.NewString(), DailyLimit: 10, MonthlyLimit: 10,
		Send: func(context.Context, uuid.UUID, string, string, string) (common.EmailDeliveryStatus, error) {
			backup++
			return common.EmailAccepted, nil
		}}
	b.Resend, b.Backup = a.Resend, a.Backup
	require.NoError(t, a.remindBrevoExpiry(t.Context(), cfg, now.AddDate(0, 0, -1)))
	assert.Zero(t, primary)
	require.NoError(t, a.remindBrevoExpiry(t.Context(), cfg, now))
	require.NoError(t, b.remindBrevoExpiry(t.Context(), cfg, now.AddDate(0, 0, 1)))
	assert.Equal(t, 1, primary)
	assert.Equal(t, 1, backup)
	cfg.BrevoExpires = "2028-03-31"
	a.Resend.Send = func(context.Context, uuid.UUID, string, string, string) (common.EmailDeliveryStatus, error) {
		primary++
		return common.EmailSubmissionUnknown, context.DeadlineExceeded
	}
	leap := time.Date(2028, 2, 29, 10, 0, 0, 0, mailZone)
	require.NoError(t, a.remindBrevoExpiry(t.Context(), cfg, leap.AddDate(0, 0, -1)))
	require.Error(t, a.remindBrevoExpiry(t.Context(), cfg, leap))
	require.Error(t, b.remindBrevoExpiry(t.Context(), cfg, leap.AddDate(0, 0, 1)))
	assert.Equal(t, 2, primary)
	assert.Equal(t, 1, backup)
}

func TestRegistrationEmailSESQuotaChain(t *testing.T) {
	a, b := registrationTestNodes(t)
	ctx := t.Context()
	ip := netip.MustParseAddr("192.0.2.91")
	var calls int
	var code string
	var delivery uuid.UUID
	a.Resend.Send = func(_ context.Context, id uuid.UUID, _, _, _ string) (common.EmailDeliveryStatus, error) {
		delivery = id
		return common.EmailQuotaExceeded, ErrRegistrationMailUnavailable
	}
	a.SES = RegistrationMailChannel{DailyLimit: 2, MonthlyLimit: 2, Send: func(_ context.Context, id uuid.UUID, _, _, body string) (common.EmailDeliveryStatus, error) {
		calls++
		assert.Equal(t, delivery, id)
		code = regexp.MustCompile(`[0-9]{8}`).FindString(body)
		if calls == 1 {
			return common.EmailSubmissionUnknown, context.DeadlineExceeded
		}
		return common.EmailAccepted, nil
	}}
	_, err := a.Start(ctx, "missing@example.org", ip, "en")
	require.ErrorIs(t, err, ErrRegistrationMailUnavailable)
	for _, status := range []common.EmailDeliveryStatus{common.EmailAccepted, common.EmailRejected, common.EmailSubmissionUnknown, common.EmailQuotaExceeded} {
		a.Backup = RegistrationMailChannel{DailyLimit: 4, MonthlyLimit: 4, Send: func(_ context.Context, id uuid.UUID, _, _, _ string) (common.EmailDeliveryStatus, error) {
			assert.Equal(t, delivery, id)
			return status, nil
		}}
		email := string(status) + "@example.org"
		token, err := a.Start(ctx, email, ip, "en")
		if status == common.EmailRejected {
			require.ErrorIs(t, err, ErrRegistrationMailUnavailable)
		} else {
			require.NoError(t, err)
		}
		if status != common.EmailQuotaExceeded {
			require.Zero(t, calls)
			continue
		}
		require.Equal(t, 1, calls)
		require.Len(t, code, 8)
		var flow model.AuthFlow
		require.NoError(t, model.DB.Last(&flow).Error)
		var record map[string]any
		require.NoError(t, common.UnmarshalJsonStr(flow.Payload, &record))
		assert.Equal(t, string(common.EmailQuotaExceeded), record["backup"])
		assert.Equal(t, string(common.EmailSubmissionUnknown), record["ses"])
		require.NoError(t, b.Confirm(ctx, email, ip, token, code, func(tx *gorm.DB, verified string) error {
			user := model.User{Username: "seslate", Email: verified}
			return user.InsertWithTx(tx, 0)
		}))
	}
	// Brevo has used its four shared slots. Only one SES slot remains.
	b.Resend, b.Backup, b.SES = a.Resend, a.Backup, a.SES
	token, err := b.Start(ctx, "last@example.org", ip, "en")
	require.NoError(t, err)
	require.NotEmpty(t, token)
	_, err = a.Start(ctx, "over@example.org", ip, "en")
	require.ErrorIs(t, err, ErrMailCapacityExhausted)
	assert.Equal(t, 2, calls)
}

func TestRegistrationEmailNoCapacityBeforeChallenge(t *testing.T) {
	a, b := registrationTestNodes(t)
	ctx := t.Context()
	ip := netip.MustParseAddr("192.0.2.94")
	const email = "recovery@example.org"
	_, err := model.CreateEmailAccount(model.DB, email, "an isolated passphrase", 0)
	require.NoError(t, err)
	target := model.EmailRecoveryTarget(email)
	require.Positive(t, target.Identity.UserID)
	previous, err := model.ReserveEmailCode(ctx, email, target)
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.AuthFlow{}).Where("intent = ?", model.EmailPassword).Update("created_at", time.Now().Add(-2*time.Minute)).Error)
	// Exercise different limits across the chain, including monthly exhaustion.
	channel := RegistrationMailChannel{DailyLimit: 1, MonthlyLimit: 4, Send: func(context.Context, uuid.UUID, string, string, string) (common.EmailDeliveryStatus, error) {
		return common.EmailAccepted, nil
	}}
	b.Resend, b.Backup, b.SES = channel, channel, channel
	b.Backup.DailyLimit, b.Backup.MonthlyLimit = 4, 1
	for name, ch := range map[string]RegistrationMailChannel{"resend": b.Resend, "backup": b.Backup, "ses": b.SES} {
		_, err := a.submit(ctx, model.EmailPassword, name, ch, uuid.New(), "subject", email, "body")
		require.NoError(t, err)
	}
	for _, address := range []string{email, "unknown@example.org"} {
		token, err := b.StartFor(ctx, model.EmailRecoveryTarget(address), address, ip, "zh-CN")
		require.ErrorIs(t, err, ErrMailCapacityExhausted)
		require.Empty(t, token)
	}
	require.NoError(t, a.ConfirmFor(ctx, target, email, ip, previous.Token, previous.Code, func(*gorm.DB, string) error { return nil }))
	// Restoring capacity allows an immediate retry without a spurious cooldown.
	b.SES.DailyLimit++
	token, err := b.StartFor(ctx, model.EmailRecoveryTarget("unknown@example.org"), "unknown@example.org", ip, "zh-CN")
	require.NoError(t, err)
	require.NotEmpty(t, token)
}

func TestRegistrationEmailSESTransport(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ses.json")
	require.Nil(t, sesAccountChannel(dir).Send)
	require.NoError(t, os.WriteFile(path, []byte(`{"access_key_id":"test","secret_access_key":"test","from":"no@example.org"}`), 0600))
	require.Nil(t, sesAccountChannel(dir).Send)
	require.NoError(t, os.WriteFile(path, []byte(`{"access_key_id":"test","secret_access_key":"test","from":"Test <no-reply@starlace-ai.com>"}`), 0600))
	original := sesHTTPClient
	t.Cleanup(func() { sesHTTPClient = original })
	for _, tc := range []struct {
		status int
		body   string
		want   common.EmailDeliveryStatus
	}{
		{200, `{"MessageId":"ok"}`, common.EmailAccepted},
		{200, `{}`, common.EmailSubmissionUnknown},
		{400, `{"message":"sensitive"}`, common.EmailRejected},
		{503, `{}`, common.EmailSubmissionUnknown},
		{0, "", common.EmailSubmissionUnknown},
	} {
		calls := 0
		client := *original
		client.Transport = accountMailTransport(func(req *http.Request) (*http.Response, error) {
			calls++
			assert.Equal(t, "https://email.ap-southeast-1.amazonaws.com/v2/email/outbound-emails", req.URL.String())
			assert.Contains(t, req.Header.Get("Authorization"), "/ap-southeast-1/ses/aws4_request")
			data, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			assert.JSONEq(t, `{"FromEmailAddress":"\"Test\" <no-reply@starlace-ai.com>","Destination":{"ToAddresses":["recipient@example.org"]},"Content":{"Simple":{"Subject":{"Charset":"UTF-8","Data":"验证码"},"Body":{"Html":{"Charset":"UTF-8","Data":"body"}}}}}`, string(data))
			if tc.status == 0 {
				return nil, context.DeadlineExceeded
			}
			return &http.Response{StatusCode: tc.status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		})
		sesHTTPClient = &client
		ch := sesAccountChannel(dir)
		require.NotNil(t, ch.Send)
		got, err := ch.Send(t.Context(), uuid.New(), "验证码", "recipient@example.org", "body")
		assert.Equal(t, tc.want, got)
		assert.Equal(t, 1, calls)
		if tc.want == common.EmailAccepted {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, ErrRegistrationMailUnavailable)
		}
	}
}
