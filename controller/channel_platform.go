package controller

import (
	"context"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

func GetPlatformBalance(c *gin.Context) {
	ch, _, err := walletChannel(c)
	if err != nil || ch.PlatformOrigin() == "" {
		common.ApiError(c, invalidWallet)
		return
	}
	origin := ch.PlatformOrigin()
	cfg, _, err := model.GetPlatformBalance(origin)
	if err != nil {
		common.ApiError(c, invalidWallet)
		return
	}
	members, err := model.PlatformBalanceMembers(origin)
	if err != nil {
		common.ApiError(c, invalidWallet)
		return
	}
	common.ApiSuccess(c, gin.H{"origin": origin, "members": members, "config": cfg})
}

func TestPlatformBalance(c *gin.Context) { configurePlatformBalance(c, false) }
func SavePlatformBalance(c *gin.Context) { configurePlatformBalance(c, true) }

func platformWalletInput(cfg model.PlatformBalance) walletInput {
	return walletInput{Mode: cfg.Mode, Endpoint: cfg.Endpoint, Field: cfg.Field, Auth: cfg.Auth, Currency: cfg.Currency, CreditsPerCNY: cfg.CreditsPerCNY}
}

func configurePlatformBalance(c *gin.Context, save bool) {
	ch, _, err := walletChannel(c)
	if err != nil || ch.PlatformOrigin() == "" {
		common.ApiError(c, invalidWallet)
		return
	}
	var cfg model.PlatformBalance
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	if c.ContentType() != "application/json" || c.ShouldBindJSON(&cfg) != nil || cfg.Origin != ch.PlatformOrigin() {
		common.ApiError(c, invalidWallet)
		return
	}
	current, previous, err := model.GetPlatformBalance(cfg.Origin)
	if err != nil || current.Revision != cfg.Revision {
		common.ApiErrorT(c, model.ErrWalletConflict.Error())
		return
	}
	if cfg.Mode == "default" {
		if !save {
			common.ApiError(c, invalidWallet)
			return
		}
	} else {
		w, err := configuredWallet(ch, nil, platformWalletInput(cfg))
		if err != nil {
			common.ApiError(c, err)
			return
		}
		amount, err := queryWallet(c.Request.Context(), w, ch)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		if !save {
			common.ApiSuccess(c, gin.H{"amount": amount, "currency": w.Currency})
			return
		}
		cfg.Endpoint, cfg.Auth, cfg.Field = w.Endpoint, w.Auth, w.Field
	}
	if err := model.SavePlatformBalance(previous, cfg); err != nil {
		common.ApiErrorT(c, model.ErrWalletConflict.Error())
		return
	}
	common.ApiSuccess(c, nil)
}

func updatePlatformBalance(ch *model.Channel, cfg model.PlatformBalance) (channelBalanceResult, error) {
	w, err := configuredWallet(ch, nil, platformWalletInput(cfg))
	if err != nil {
		return channelBalanceResult{}, err
	}
	amount, err := queryWallet(context.Background(), w, ch)
	if err != nil {
		return channelBalanceResult{}, err
	}
	usd := amount
	switch w.Currency {
	case "credits":
		usd = 0
	case "CNY":
		rate := operation_setting.USDExchangeRate
		if !operation_setting.ValidCNYRate(rate) {
			return channelBalanceResult{}, invalidWallet
		}
		usd = amount / rate
	}
	return storeChannelAmount(ch, amount, w.Currency, usd)
}

// Keep a platform together even if its matching channels are interleaved by
// the requested sort. Order platforms by first match, with Other channels last.
func paginateChannelPlatforms(channels []*model.Channel, offset, limit int) ([]*model.Channel, int) {
	groups := make(map[string][]*model.Channel)
	var origins []string
	for _, ch := range channels {
		origin := ch.PlatformOrigin()
		if _, ok := groups[origin]; !ok && origin != "" {
			origins = append(origins, origin)
		}
		groups[origin] = append(groups[origin], ch)
	}
	if len(groups[""]) > 0 {
		origins = append(origins, "")
	}
	start := min(max(offset, 0), len(origins))
	end := start + min(limit, len(origins)-start)
	var page []*model.Channel
	for _, origin := range origins[start:end] {
		page = append(page, groups[origin]...)
	}
	return page, len(origins)
}

// The ordinary list and search contracts stay flat. Supply the canonical
// origin only in platform mode, so the UI uses the same rules as settings.
type platformChannel struct {
	*model.Channel
	Origin string `json:"platform_origin"`
}

func channelListItems(channels []*model.Channel, platformMode bool) any {
	for _, ch := range channels {
		clearChannelInfo(ch)
	}
	if !platformMode {
		return channels
	}
	items := make([]platformChannel, 0, len(channels))
	for _, ch := range channels {
		items = append(items, platformChannel{Channel: ch, Origin: ch.PlatformOrigin()})
	}
	return items
}
