package model

import (
	"crypto/sha256"
	"fmt"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
)

// Only explicit root URLs on single-key API channels identify a platform.
// Paths can identify independent tenants, even on the same host.
func (ch *Channel) PlatformOrigin() string {
	switch ch.Type {
	case constant.ChannelTypeOpenAI, constant.ChannelTypeAnthropic, constant.ChannelTypeGemini, constant.ChannelTypeCustom, constant.ChannelTypeSub2API, constant.ChannelTypeNewAPI:
	default:
		return ""
	}
	if ch.BaseURL == nil || ch.ChannelInfo.IsMultiKey {
		return ""
	}
	u, err := url.Parse(*ch.BaseURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		(u.Port() != "" && u.Port() != "443") || strings.HasSuffix(u.Host, ":") ||
		(u.EscapedPath() != "" && u.EscapedPath() != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return ""
	}
	return "https://" + strings.TrimSuffix(strings.ToLower(u.Host), ":443")
}

// Platform settings use the existing option store, but are managed only by
// channel administrators. Never publish them through the site settings API.
const platformOptionPrefix = "channel-platform-"

type PlatformBalance struct {
	Origin        string   `json:"origin"`
	Mode          string   `json:"mode"`
	Currency      string   `json:"currency"`
	CreditsPerCNY *float64 `json:"credits_per_cny,omitempty"`
	Endpoint      string   `json:"url"`
	Field         string   `json:"field"`
	Auth          string   `json:"auth"`
	Revision      string   `json:"revision"`
}

func PlatformBalanceMembers(origin string) ([]int, error) {
	var channels []Channel
	err := DB.Select("id", "type", "base_url", "channel_info", "balance_wallet_id").Order("id").Find(&channels).Error
	ids := []int{}
	for i := range channels {
		ch := &channels[i]
		if ch.BalanceWalletID == 0 && ch.PlatformOrigin() == origin {
			ids = append(ids, ch.Id)
		}
	}
	return ids, err
}

func GetPlatformBalance(origin string) (PlatformBalance, Option, error) {
	key := fmt.Sprintf("%s%x", platformOptionPrefix, sha256.Sum256([]byte(origin)))
	opt := Option{Key: key}
	cfg := PlatformBalance{Origin: origin, Mode: "default", Currency: "USD", Field: "remaining", Auth: "bearer"}
	result := DB.Limit(1).Find(&opt)
	if result.Error != nil {
		return cfg, opt, result.Error
	}
	if result.RowsAffected == 0 {
		// Both platforms settle in yuan, regardless of the symbol or unit
		// printed by their Sub2API dashboards.
		if origin == "https://kumoapi.com" || origin == "https://tntapi.com" {
			cfg.Mode, cfg.Currency = "usage", "CNY"
		}
		return cfg, opt, nil
	}
	if common.UnmarshalJsonStr(opt.Value, &cfg) != nil || cfg.Origin != origin || cfg.Revision == "" || (cfg.Mode != "usage" && cfg.Mode != "custom") {
		return cfg, opt, common.NewMessage("Invalid balance settings")
	}
	return cfg, opt, nil
}

// Compare the original row again after the upstream test, without holding a
// transaction over a network request.
func SavePlatformBalance(previous Option, cfg PlatformBalance) error {
	if cfg.Mode == "default" && previous.Value == "" {
		return nil
	}
	cfg.Revision = common.GetUUID()
	data, err := common.Marshal(cfg)
	if err != nil {
		return err
	}
	if previous.Value == "" {
		return DB.Create(&Option{Key: previous.Key, Value: string(data)}).Error
	}
	query := DB.Where(&previous)
	if cfg.Mode == "default" {
		query = query.Delete(&Option{})
	} else {
		query = query.Model(&Option{}).Update("value", string(data))
	}
	if query.Error != nil {
		return query.Error
	}
	if query.RowsAffected != 1 {
		return common.NewMessage("Invalid balance settings")
	}
	return nil
}
