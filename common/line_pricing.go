package common

import "sync/atomic"

// Published snapshots are immutable. A nil price map denotes an official-price
// line; an empty map is a custom line with no sellable models.
type LinePricing struct {
	Version      int64                        `json:"version"`
	Enabled      bool                         `json:"enabled"`
	BonusEnabled bool                         `json:"bonus_enabled"`
	Levels       []VIPLevel                   `json:"levels"`
	Custom       map[string]map[string]string `json:"custom"`
	Sources      map[string]PriceSource       `json:"sources"`
}

type PriceSource struct {
	Preset      bool   `json:"preset,omitempty"`
	URL         string `json:"url"`
	Date        string `json:"date"`
	Fingerprint string `json:"fingerprint"`
}

type VIPLevel struct {
	Threshold int64 `json:"threshold"` // wallet quota, excluding gifts
	BonusBPS  int64 `json:"bonus_bps"`
}

func (p *LinePricing) CustomLine(group string) bool {
	return p.Enabled && p.Custom[group] != nil
}

var linePricing atomic.Pointer[LinePricing]
var legacyPricing = &LinePricing{}

func CurrentLinePricing() *LinePricing {
	if p := linePricing.Load(); p != nil {
		return p
	}
	return legacyPricing
}

func PublishLinePricing(p *LinePricing) { linePricing.Store(p) }
