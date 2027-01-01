package service

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

type InventorySender struct {
	token  string
	topic  alertTopic
	client *http.Client
}

func NewInventorySender() (*InventorySender, error) {
	file := InventoryFile("INVENTORY_ALERT_FILE", "inventory-alert.json")
	if file == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(file)
	var pair []string
	if err != nil || common.Unmarshal(raw, &pair) != nil || len(pair) != 2 || pair[0] == "" || strings.ContainsAny(pair[0], "/?#") {
		return nil, errors.New("invalid inventory alert configuration")
	}
	var topic alertTopic
	if v := model.ActiveRuntime.Load(); v != nil {
		topic = v.Config.InventoryTopic
	} else {
		topic, err = readAlertTopic(file + ".topic")
		if err != nil || topic.ThreadID <= 0 || strconv.FormatInt(topic.ChatID, 10) != pair[1] {
			return nil, errors.New("inventory topic missing or mismatched")
		}
	}
	return &InventorySender{token: pair[0], topic: topic, client: &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// Only a definitive Telegram rejection is safe to retry without operator review.
func (s *InventorySender) send(ctx context.Context, message string) (string, int64, int64) {
	topic := s.topic
	if v := model.ActiveRuntime.Load(); v != nil {
		topic = v.Config.InventoryTopic
	}
	body := url.Values{"chat_id": {strconv.FormatInt(topic.ChatID, 10)}, "message_thread_id": {strconv.FormatInt(topic.ThreadID, 10)}, "text": {message}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.telegram.org/bot"+s.token+"/sendMessage", strings.NewReader(body.Encode()))
	if err != nil {
		return "failed", 0, 0
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := s.client.Do(req)
	if err != nil {
		return "unknown", 0, 0
	}
	defer res.Body.Close()
	var v struct {
		OK         *bool
		Error      int `json:"error_code"`
		Parameters struct {
			After int64 `json:"retry_after"`
		}
		Result struct {
			Chat   struct{ ID int64 }
			Thread int64 `json:"message_thread_id"`
			ID     int64 `json:"message_id"`
		}
	}
	if common.DecodeJson(res.Body, &v) != nil || v.OK == nil {
		return "unknown", 0, 0
	}
	if !*v.OK && v.Error == res.StatusCode && v.Error >= 400 && v.Error < 500 {
		if v.Error == 429 {
			return "pending", 0, max(1, v.Parameters.After)
		}
		return "failed", 0, 0
	}
	if res.StatusCode != 200 || !*v.OK || v.Result.Chat.ID != topic.ChatID || v.Result.Thread != topic.ThreadID || v.Result.ID <= 0 {
		return "unknown", 0, 0
	}
	return "sent", v.Result.ID, 0
}
func FinishInventoryDelivery(db *gorm.DB, event model.InventoryEvent, from string, now int64) error {
	return db.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&model.InventoryEvent{}).Where("id = ? AND status = ? AND attempts = ?", event.ID, from, event.Attempts).Updates(map[string]any{"status": event.Status, "receipt": event.Receipt, "due": event.Due, "operator": event.Operator})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return model.ErrInventoryConflict
		}
		if event.Attempts > 0 {
			if err := tx.Model(&model.InventoryDelivery{}).Where("event_id = ? AND attempt = ?", event.ID, event.Attempts).Updates(map[string]any{"status": event.Status, "receipt": event.Receipt, "operator": event.Operator}).Error; err != nil {
				return err
			}
		}
		if event.Kind != "risk" || event.Status != "sent" {
			return nil
		}
		return model.ConfirmInventoryClocks(tx, event.Platform, func(st *model.InventoryState) error {
			if st.Clocks == "" {
				return nil
			}
			var clocks inventoryClocks
			if err := common.UnmarshalJsonStr(st.Clocks, &clocks); err != nil {
				return err
			}
			for _, c := range []*inventoryTimer{&clocks.Balance, &clocks.Speed} {
				if c.Pending == event.ID {
					c.Pending = 0
					c.Sent = now
				}
			}
			return clocks.save(st)
		})
	})
}
func (s *InventorySender) Deliver(db *gorm.DB, now int64) error {
	var e model.InventoryEvent
	err := db.Where("status = ? AND due <= ? AND platform IN (?)", "pending", now, db.Model(&model.InventoryPlatform{}).Select("id").Where("mode = ?", "live")).Order("id").Limit(1).Find(&e).Error
	if err == nil && e.ID == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	claimed := false
	err = db.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&model.InventoryEvent{}).Where("id = ? AND status = ? AND attempts = ?", e.ID, "pending", e.Attempts).Updates(map[string]any{"status": "sending", "attempts": e.Attempts + 1})
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		e.Attempts++
		claimed = true
		return tx.Create(&model.InventoryDelivery{EventID: e.ID, Attempt: e.Attempts, Started: now, Status: "sending", Operator: e.Operator}).Error
	})
	if err != nil || !claimed {
		return err
	}
	status, receipt, delay := s.send(context.Background(), e.Message)
	if status == "pending" && e.Attempts >= 4 {
		status = "failed"
	}
	e.Status = status
	e.Receipt = receipt
	e.Due = now + max(delay, int64(1<<min(e.Attempts, 8)))
	return FinishInventoryDelivery(db, e, "sending", time.Now().Unix())
}
