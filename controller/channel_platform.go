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
		w, err := configuredWallet(ch, nil, walletInput{Mode: cfg.Mode, Endpoint: cfg.Endpoint, Field: cfg.Field, Auth: cfg.Auth, Currency: cfg.Currency})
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
	w, err := configuredWallet(ch, nil, walletInput{Mode: cfg.Mode, Endpoint: cfg.Endpoint, Field: cfg.Field, Auth: cfg.Auth, Currency: cfg.Currency})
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
