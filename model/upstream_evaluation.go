package model

// UpstreamSnapshot stores the most recent successful reads. Failures only
// advance Attempt, so a temporary outage never looks like a mass delisting.
type UpstreamSnapshot struct {
	ChannelID    int `gorm:"primaryKey;autoIncrement:false"`
	Attempt      int64
	Balance      *float64
	BalanceUnit  string
	BalanceState string
	CatalogAt    int64
	QuotesAt     int64
	Catalog      string `gorm:"type:text"`
	Quotes       string `gorm:"type:text"`
	Changes      string `gorm:"type:text"`
}

type UpstreamReview struct {
	ChannelID   int    `gorm:"primaryKey;autoIncrement:false" json:"channel_id"`
	Model       string `gorm:"primaryKey;size:191" json:"model"`
	Grade       string `gorm:"size:8" json:"grade"`
	Performance bool   `json:"performance"`
	Capability  bool   `json:"capability"`
	Evidence    string `gorm:"type:text" json:"evidence"`
	Reviewer    int    `json:"reviewer"`
	ReviewedAt  int64  `json:"reviewed_at"`
}
