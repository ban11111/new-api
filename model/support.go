package model

import (
	"errors"
	"gorm.io/gorm"
	"time"
)

type SupportTicket struct {
	ID        int    `json:"id" gorm:"primaryKey"`
	UserID    int    `json:"user_id" gorm:"index"`
	Subject   string `json:"subject" gorm:"size:100"`
	Status    string `json:"status" gorm:"size:16"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at" gorm:"index"`
}

type TicketMessage struct {
	ID        int    `json:"id" gorm:"primaryKey"`
	TicketID  int    `json:"ticket_id" gorm:"index"`
	AuthorID  int    `json:"-"`
	Staff     bool   `json:"staff"`
	Body      string `json:"body" gorm:"type:text"`
	CreatedAt int64  `json:"created_at"`
}

var ErrTicketUnavailable = errors.New("ticket unavailable")

func TicketScope(tx *gorm.DB, user int, staff bool) *gorm.DB {
	q := tx.Model(&SupportTicket{})
	if !staff {
		return q.Where("user_id = ?", user)
	}
	return q
}

func WriteTicket(user, id int, staff bool, subject, body string) (SupportTicket, error) {
	var ticket SupportTicket
	err := DB.Transaction(func(tx *gorm.DB) error {
		if id == 0 {
			if staff || subject == "" || body == "" {
				return ErrTicketUnavailable
			}
			paid, err := netPaidFen(tx, user)
			if err != nil {
				return err
			}
			if paid < 10000 {
				return ErrTicketUnavailable
			}
			ticket = SupportTicket{UserID: user, Subject: subject, Status: "open"}
			if err := tx.Create(&ticket).Error; err != nil {
				return err
			}
		} else {
			if err := lockForUpdate(TicketScope(tx, user, staff)).First(&ticket, id).Error; err != nil {
				return err
			}
			if ticket.Status == "closed" {
				return ErrTicketUnavailable
			}
			ticket.Status = "open"
			if staff {
				ticket.Status = "answered"
			}
			if body == "" {
				ticket.Status = "closed"
			}
			ticket.UpdatedAt = time.Now().Unix()
			if err := tx.Model(&ticket).Select("Status", "UpdatedAt").Updates(&ticket).Error; err != nil {
				return err
			}
		}
		if body == "" {
			return nil
		}
		return tx.Create(&TicketMessage{TicketID: ticket.ID, AuthorID: user, Staff: staff, Body: body}).Error
	})
	return ticket, err
}
