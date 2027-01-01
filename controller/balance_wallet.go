package controller

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"golang.org/x/sync/singleflight"
)

type walletInput struct {
	Mode          string   `json:"mode"`
	Name          string   `json:"name"`
	Endpoint      string   `json:"url"`
	Field         string   `json:"field"`
	Currency      string   `json:"currency"`
	CreditsPerCNY *float64 `json:"credits_per_cny,omitempty"`
	Auth          string   `json:"auth"`
	Dedicated     bool     `json:"dedicated"`
	Token         string   `json:"token"`
	Interval      int      `json:"interval"`
	AutoDisable   bool     `json:"auto_disable"`
	WalletID      int      `json:"wallet_id"`
	Revision      string   `json:"revision"`
}

var walletField = regexp.MustCompile(`^[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+)*$`)
var walletTransport = service.NewWalletHTTPClient().Do
var walletRefreshes singleflight.Group
var invalidWallet = common.NewMessage("Invalid balance settings")
var invalidCredential = common.NewMessage("Check the balance token and query URL")

// Bind ciphertext to the channel and exact destination. A different URL or
// authentication header requires a new token, even for the same host.
func walletCipher(w *model.BalanceWallet) (cipher.AEAD, []byte, error) {
	if os.Getenv("CRYPTO_SECRET") == "" && os.Getenv("SESSION_SECRET") == "" {
		return nil, nil, common.NewMessage("Set a persistent CRYPTO_SECRET to store balance tokens")
	}
	key := sha256.Sum256([]byte("channel-wallet-v1:" + common.CryptoSecret))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, nil, err
	}
	seal, err := cipher.NewGCMWithRandomNonce(block)
	return seal, []byte(fmt.Sprintf("%d|%s|%s", w.OwnerID, w.Auth, w.Endpoint)), err
}

func walletKey(w *model.BalanceWallet, c *model.Channel) (string, error) {
	if w.OwnerID != c.Id {
		return "", invalidCredential
	}
	if w.Secret != "" {
		seal, aad, err := walletCipher(w)
		if err != nil {
			return "", err
		}
		b, err := base64.StdEncoding.DecodeString(w.Secret)
		if err != nil {
			return "", invalidCredential
		}
		token, err := seal.Open(nil, nil, b, aad)
		if err != nil {
			return "", invalidCredential
		}
		return string(token), nil
	}
	base, err := url.Parse(c.GetBaseURL())
	if err != nil || base.Scheme != "https" || base.User != nil || c.ChannelInfo.IsMultiKey {
		return "", invalidCredential
	}
	target, err := url.Parse(w.Endpoint)
	if err != nil || !strings.EqualFold(base.Host, target.Host) || target.Scheme != base.Scheme {
		return "", common.NewMessage("Use a separate token for another origin")
	}
	return strings.TrimSpace(c.Key), nil
}

func validCreditsPerCNY(rate *float64) bool {
	return rate != nil && *rate > 0 && !math.IsInf(*rate, 0)
}

func configuredWallet(c *model.Channel, old *model.BalanceWallet, in walletInput) (*model.BalanceWallet, error) {
	if !slices.Contains([]int{0, 10, 30, 60}, in.Interval) || len([]rune(in.Name)) > 80 {
		return nil, invalidWallet
	}
	w := &model.BalanceWallet{OwnerID: c.Id, Revision: common.GetUUID(), Name: strings.TrimSpace(in.Name), Mode: in.Mode, Endpoint: strings.TrimSpace(in.Endpoint), Field: strings.TrimSpace(in.Field), Auth: in.Auth, Currency: in.Currency, RefreshMinutes: in.Interval, AutoDisable: in.AutoDisable}
	switch in.Currency {
	case "credits_to_cny":
		if !validCreditsPerCNY(in.CreditsPerCNY) {
			return nil, invalidWallet
		}
		w.Currency, w.CreditsPerCNY = "CNY", in.CreditsPerCNY
	case "USD", "CNY", "credits":
		if in.CreditsPerCNY != nil {
			return nil, invalidWallet
		}
	default:
		return nil, invalidWallet
	}
	switch in.Mode {
	case "usage":
		base, err := url.Parse(c.GetBaseURL())
		if err != nil || base.Scheme != "https" || base.User != nil || base.Hostname() == "" {
			return nil, invalidWallet
		}
		w.Endpoint = "https://" + base.Host + "/v1/usage"
		w.Field = "remaining"
		w.Auth = "bearer"
	case "custom":
		if !walletField.MatchString(w.Field) || len(w.Field) > 160 {
			return nil, invalidWallet
		}
		if !slices.Contains([]string{"bearer", "x-api-key", "api-key"}, w.Auth) {
			return nil, invalidWallet
		}
	default:
		return nil, invalidWallet
	}
	u, err := url.Parse(w.Endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || len(w.Endpoint) > 2048 || u.Port() != "" && u.Port() != "443" {
		return nil, common.NewMessage("Use a public HTTPS URL without credentials or query parameters")
	}
	if in.Dedicated {
		token := strings.TrimSpace(in.Token)
		if token == "" {
			if old == nil || old.OwnerID != c.Id || old.Secret == "" || old.Endpoint != w.Endpoint || old.Auth != w.Auth {
				return nil, invalidCredential
			}
			w.Secret = old.Secret
		} else {
			seal, aad, err := walletCipher(w)
			if err != nil {
				return nil, err
			}
			w.Secret = base64.StdEncoding.EncodeToString(seal.Seal(nil, nil, []byte(token), aad))
		}
	}
	return w, nil
}

func queryWallet(ctx context.Context, w *model.BalanceWallet, c *model.Channel) (float64, error) {
	key, err := walletKey(w, c)
	if err != nil {
		return 0, err
	}
	if key == "" || strings.ContainsAny(key, "\r\n") || len(key) > 8192 {
		return 0, invalidCredential
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.Endpoint, nil)
	if err != nil {
		return 0, invalidWallet
	}
	req.Header.Set("Accept", "application/json")
	switch w.Auth {
	case "bearer":
		req.Header.Set("Authorization", "Bearer "+key)
	case "x-api-key", "api-key":
		req.Header.Set(w.Auth, key)
	default:
		return 0, invalidWallet
	}
	resp, err := walletTransport(req)
	if err != nil {
		return 0, common.NewMessage("Balance request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		noteInventoryLimit(ctx, resp)
		return 0, common.NewMessage("The source returned HTTP {{status}}", map[string]any{"status": resp.StatusCode})
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBalanceResponseBytes+1))
	invalid := common.NewMessage("Balance response not recognized")
	if err != nil || len(body) > maxBalanceResponseBytes || !gjson.ValidBytes(body) {
		return 0, invalid
	}
	obj := gjson.ParseBytes(body)
	if !obj.IsObject() || obj.Get("success").Raw == "false" || obj.Get("isValid").Raw == "false" || obj.Get("error").Value() != nil {
		return 0, invalid
	}
	v := obj.Get(w.Field)
	if w.Mode == "usage" {
		sub := obj.Get("subscription")
		if sub.IsObject() && sub.Get("daily_limit_usd").Value() == nil && sub.Get("weekly_limit_usd").Value() == nil && sub.Get("monthly_limit_usd").Value() == nil {
			return 0, invalid
		}
		if v.Type == gjson.Null {
			v = obj.Get("balance")
		}
	}
	if v.Type != gjson.Number && v.Type != gjson.String {
		return 0, invalid
	}
	amount, err := strconv.ParseFloat(v.String(), 64)
	if err != nil || math.IsNaN(amount) || math.IsInf(amount, 0) {
		return 0, invalid
	}
	return walletDisplayAmount(w, amount)
}

func walletDisplayAmount(w *model.BalanceWallet, amount float64) (float64, error) {
	invalid := common.NewMessage("Balance response not recognized")
	// Only convert fresh upstream values. Every stored snapshot already uses
	// the wallet's display currency, including snapshots retained on failure.
	if rate := w.CreditsPerCNY; rate != nil {
		if w.Currency != "CNY" || !validCreditsPerCNY(rate) {
			return 0, invalidWallet
		}
		cny := amount / *rate
		if math.IsInf(cny, 0) || (amount != 0 && cny == 0) {
			return 0, invalid
		}
		return cny, nil
	}
	return amount, nil
}

func walletChannel(c *gin.Context) (*model.Channel, *model.BalanceWallet, error) {
	c.Header("Cache-Control", "no-store")
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		return nil, nil, invalidWallet
	}
	ch, err := model.GetChannelById(id, true)
	if err != nil || ch.Type == constant.ChannelTypeTaskPlugin || ch.Type == constant.ChannelTypeCodex {
		return nil, nil, invalidWallet
	}
	if ch.BalanceWalletID == 0 {
		return ch, nil, nil
	}
	w, err := model.GetBalanceWallet(ch.BalanceWalletID)
	if err != nil {
		return nil, nil, invalidWallet
	}
	return ch, w, nil
}

func GetBalanceWallet(c *gin.Context) {
	ch, w, err := walletChannel(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	options, err := model.SharedBalanceWallets()
	if err != nil {
		common.ApiError(c, invalidWallet)
		return
	}
	config := walletInput{Mode: "default", Currency: "CNY", Auth: "bearer", Field: "remaining"}
	linked := []int{}
	if w != nil {
		config.Revision = w.Revision
		if w.OwnerID == ch.Id {
			config = walletInput{Mode: w.Mode, Name: w.Name, Endpoint: w.Endpoint, Field: w.Field, Auth: w.Auth, Currency: w.Currency, Interval: w.RefreshMinutes, AutoDisable: w.AutoDisable, Dedicated: w.Secret != "", Revision: w.Revision}
			if w.CreditsPerCNY != nil {
				config.Currency, config.CreditsPerCNY = "credits_to_cny", w.CreditsPerCNY
			}
		} else {
			config.Mode = "shared"
			config.WalletID = w.ID
		}
		if err := model.DB.Model(&model.Channel{}).Where("balance_wallet_id = ?", w.ID).Order("id").Pluck("id", &linked).Error; err != nil {
			common.ApiError(c, invalidWallet)
			return
		}
	}
	common.ApiSuccess(c, gin.H{"config": config, "wallets": options, "members": linked})
}

func TestBalanceWallet(c *gin.Context) { configureBalanceWallet(c, false) }
func SaveBalanceWallet(c *gin.Context) { configureBalanceWallet(c, true) }

func configureBalanceWallet(c *gin.Context, save bool) {
	ch, old, err := walletChannel(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	var in walletInput
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	if c.ContentType() != "application/json" || c.ShouldBindJSON(&in) != nil {
		common.ApiError(c, invalidWallet)
		return
	}
	if old != nil && old.Revision != in.Revision || old == nil && in.Revision != "" {
		common.ApiErrorT(c, model.ErrWalletConflict.Error())
		return
	}
	var w *model.BalanceWallet
	switch in.Mode {
	case "default":
		if !save {
			common.ApiError(c, invalidWallet)
			return
		}
	case "shared":
		w, err = model.GetBalanceWallet(in.WalletID)
		if err != nil || w.Name == "" || w.OwnerID == ch.Id {
			common.ApiError(c, invalidWallet)
			return
		}
	default:
		w, err = configuredWallet(ch, old, in)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		w.Amount, err = queryWallet(c.Request.Context(), w, ch)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		w.CheckedAt = time.Now().Unix()
		w.Schedule(w.CheckedAt)
	}
	if save {
		if err := model.SaveBalanceWallet(ch, in.Revision, w); err != nil {
			if errors.Is(err, model.ErrWalletLinked) || errors.Is(err, model.ErrWalletConflict) {
				common.ApiErrorT(c, err.Error())
			} else {
				common.ApiError(c, invalidWallet)
			}
			return
		}
		model.BumpSyncTopic(model.SyncTopicChannels)
	}
	if w == nil {
		common.ApiSuccess(c, nil)
		return
	}
	common.ApiSuccess(c, gin.H{"amount": w.Amount, "currency": w.Currency, "wallet_name": w.Name, "checked_at": w.CheckedAt, "error": w.LastError})
}

func refreshWallet(ctx context.Context, id int) (*model.BalanceWallet, error) {
	result, err, _ := walletRefreshes.Do(strconv.Itoa(id), func() (any, error) {
		w, err := model.GetBalanceWallet(id)
		if err != nil {
			return nil, invalidWallet
		}
		owner, err := model.GetChannelById(w.OwnerID, true)
		if err != nil || owner.BalanceWalletID != id {
			return nil, invalidWallet
		}
		amount, queryErr := queryWallet(ctx, w, owner)
		failure := ""
		if queryErr != nil {
			failure = queryErr.Error()
		}
		channels, err := model.RecordWalletResult(w, amount, failure)
		if err != nil {
			return nil, invalidWallet
		}
		if queryErr != nil {
			return nil, queryErr
		}
		if w.AutoDisable && amount <= 0 {
			for _, ch := range channels {
				if ch.Status == common.ChannelStatusEnabled && ch.GetAutoBan() {
					service.DisableChannel(*types.NewChannelError(ch.Id, ch.Type, ch.Name, false, "", true), "Insufficient balance")
				}
			}
		}
		return w, nil
	})
	if err != nil {
		return nil, err
	}
	return result.(*model.BalanceWallet), nil
}

func refreshDueWallets(ctx context.Context) (channelBalanceSummary, error) {
	var summary channelBalanceSummary
	wallets, err := model.DueBalanceWallets(common.GetTimestamp())
	if err != nil {
		return summary, err
	}
	var firstErr error
	for _, w := range wallets {
		if ctx.Err() != nil {
			return summary, ctx.Err()
		}
		now := common.GetTimestamp()
		// Let the next live sample publish the due wallet too. Keep the
		// standalone scheduler for slower/stopped collectors and auto-disable.
		if service.InventoryActive() && !w.AutoDisable && now-w.NextAt < 90 {
			var st model.InventoryState
			err := model.DB.WithContext(ctx).Where("platform IN (?)",
				model.DB.Model(&model.InventoryPlatform{}).Select("id").Where("source = ? AND mode = ?", w.OwnerID, "live")).
				Where("attempt >= ? AND next_due <= ?", now-90, now+60).Limit(1).Find(&st).Error
			if err != nil {
				return summary, err
			}
			if st.Platform != 0 {
				continue
			}
		}
		ok, err := model.ClaimBalanceWallet(&w, now)
		if err != nil {
			return summary, err
		}
		if !ok {
			continue
		}
		summary.Queried++
		if _, err := refreshWallet(ctx, w.ID); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return summary, firstErr
}
