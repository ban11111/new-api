package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"golang.org/x/text/currency"
	"gorm.io/gorm"
)

var ErrInvoiceConflict = errors.New("invoice state changed")
var ErrInvoiceInput = errors.New("invalid invoice details")

type WalletInvoice struct {
	ID       int
	TopUpID  int    `gorm:"uniqueIndex;not null"`
	Number   string `gorm:"size:40;uniqueIndex;not null"`
	Manual   bool
	IssuedAt int64
	Version  int
	Name     string
}

// All amounts are exact decimal strings in the original currency.
type InvoicePayment struct {
	Currency    string `json:"currency"`
	Paid        string `json:"paid"`
	Refunded    string `json:"refunded"`
	Held        string `json:"held"`
	ChargedBack string `json:"charged_back"`
	Credits     string `json:"credits"`
	PaidAt      int64  `json:"paid_at"`
}

type InvoiceRevision struct {
	ID             int
	InvoiceID      int `gorm:"uniqueIndex:invoice_version;not null"`
	Version        int `gorm:"uniqueIndex:invoice_version;not null"`
	Number         string
	Name           string
	IssuedAt       int64
	Template       int
	Reference      string
	Method         string
	Reason         string
	CreatedAt      int64
	InvoicePayment `gorm:"embedded"`
}

type InvoiceReview struct {
	ID         int
	TopUpID    int `gorm:"index;not null"`
	Applicant  int
	Name       string
	Status     string `gorm:"size:16;index"`
	CreatedAt  int64
	Reviewer   int
	ReviewedAt int64
	Reason     string
}

type InvoiceNameRequest struct {
	InvoiceReview `gorm:"embedded"`
	OldName       string
}

type InvoiceVerificationRequest struct {
	InvoiceReview  `gorm:"embedded"`
	Evidence       string
	InvoicePayment `gorm:"embedded"`
}

type InvoiceInfo struct {
	Payment   *InvoicePayment `json:"payment,omitempty"`
	State     string          `json:"state"`
	Number    string          `json:"number,omitempty"`
	Version   int             `json:"version,omitempty"`
	Name      string          `json:"name,omitempty"`
	RequestID int             `json:"request_id,omitempty"`
	Requested string          `json:"requested,omitempty"`
	Reason    string          `json:"reason,omitempty"`
}

func (o TopUp) invoiceEligible() bool {
	return o.Status == common.TopUpStatusSuccess && o.UserId > 0 && o.Amount > 0 && o.InvoiceReceipt != "sandbox" && o.TradeNo != "" && !strings.HasPrefix(o.TradeNo, "fde_sandbox_") && o.PaymentMethod != PaymentMethodBalance && o.PaymentProvider != PaymentProviderBalance
}

// Only the session-bound live checkout freezes the paid CNY face value.
// For legacy channels a quote (including payment_cny) isn't proof of payment.
func (o TopUp) invoicePayment() (InvoicePayment, bool) {
	if !o.invoiceEligible() || o.InvoiceReceipt == "manual" {
		return InvoicePayment{}, false
	}
	if o.InvoiceReceipt != "" {
		var p InvoicePayment
		if common.UnmarshalJsonStr(o.InvoiceReceipt, &p) != nil || p.normalize(common.GetTimestamp()) != nil {
			return InvoicePayment{}, false
		}
		return p, true
	}
	var s FDEOrderSnapshot
	if !strings.HasPrefix(o.TradeNo, "fde_live_stripe_") || o.PaymentProvider != PaymentProviderStripe || o.PaymentMethod != PaymentMethodStripe || o.Amount > 5000 || o.PrincipalQuota <= 0 || o.CompleteTime <= 0 || common.UnmarshalJsonStr(o.VIPSnapshot, &s) != nil || s.SessionID == "" {
		return InvoicePayment{}, false
	}
	var refunded int64
	for id, event := range s.Changes {
		if strings.HasPrefix(id, "re_") && event.Status == "succeeded" {
			if event.Fen <= 0 || event.Fen > o.Amount*100-refunded {
				return InvoicePayment{}, false
			}
			refunded += event.Fen
		}
	}
	if s.ReversedFen < refunded || s.ReversedFen > o.Amount*100 || s.HeldFen < 0 || s.HeldFen > o.Amount*100-s.ReversedFen {
		return InvoicePayment{}, false
	}
	return InvoicePayment{Currency: "CNY", Paid: decimal.NewFromInt(o.Amount).StringFixed(2), Credits: decimal.NewFromInt(o.Amount).String(), PaidAt: o.CompleteTime, Refunded: decimal.New(refunded, -2).StringFixed(2), ChargedBack: decimal.New(s.ReversedFen-refunded, -2).StringFixed(2), Held: decimal.New(s.HeldFen, -2).StringFixed(2)}, true
}

func validInvoiceText(s string, limit int) bool {
	return s != "" && utf8.ValidString(s) && utf8.RuneCountInString(s) <= limit && strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

func (p *InvoicePayment) normalize(now int64) error {
	unit, err := currency.ParseISO(p.Currency)
	if err != nil || p.Currency != unit.String() || p.Currency == "XXX" || p.PaidAt <= 0 || p.PaidAt > now {
		return ErrInvoiceInput
	}
	digits, _ := currency.Standard.Rounding(unit)
	remaining := decimal.Zero
	for _, field := range []*string{&p.Paid, &p.Refunded, &p.ChargedBack, &p.Held, &p.Credits} {
		if *field == "" && field != &p.Paid && field != &p.Credits {
			*field = "0"
		}
		if len(*field) > 18 || strings.ContainsAny(*field, "eE+-") {
			return ErrInvoiceInput
		}
		value, err := decimal.NewFromString(*field)
		if err != nil || value.IsNegative() {
			return ErrInvoiceInput
		}
		if field == &p.Credits {
			if !value.IsPositive() || value.Exponent() < -8 {
				return ErrInvoiceInput
			}
			*field = value.String()
			continue
		}
		if value.Exponent() < -int32(digits) {
			return ErrInvoiceInput
		}
		*field = value.StringFixed(int32(digits))
		if field == &p.Paid {
			if !value.IsPositive() {
				return ErrInvoiceInput
			}
			remaining = value
		} else {
			remaining = remaining.Sub(value)
		}
	}
	if remaining.IsNegative() {
		return ErrInvoiceInput
	}
	return nil
}

func InvoiceSummaries(ctx context.Context, orders []*TopUp) (map[int]InvoiceInfo, error) {
	out := make(map[int]InvoiceInfo)
	ids := make([]int, 0, len(orders))
	for _, o := range orders {
		if !o.invoiceEligible() {
			continue
		}
		state := "verify"
		if _, ok := o.invoicePayment(); ok {
			state = "ready"
		}
		out[o.Id] = InvoiceInfo{State: state}
		ids = append(ids, o.Id)
	}
	if len(ids) == 0 {
		return out, nil
	}
	db := DB.WithContext(ctx)
	var invoices []WalletInvoice
	if err := db.Where("top_up_id IN ?", ids).Find(&invoices).Error; err != nil {
		return nil, err
	}
	for _, inv := range invoices {
		out[inv.TopUpID] = InvoiceInfo{State: "issued", Name: inv.Name, Version: inv.Version, Number: inv.Number}
	}
	var versions []InvoiceRevision
	if len(invoices) > 0 {
		if err := db.Model(&InvoiceRevision{}).Joins("JOIN wallet_invoices ON wallet_invoices.id = invoice_revisions.invoice_id AND wallet_invoices.version = invoice_revisions.version").Where("wallet_invoices.top_up_id IN ? AND wallet_invoices.manual = ?", ids, true).Find(&versions).Error; err != nil {
			return nil, err
		}
		byID := make(map[int]int, len(invoices))
		for _, inv := range invoices {
			byID[inv.ID] = inv.TopUpID
		}
		for _, row := range versions {
			id := byID[row.InvoiceID]
			info := out[id]
			info.Payment = &row.InvoicePayment
			out[id] = info
		}
	}
	for _, table := range []any{&InvoiceVerificationRequest{}, &InvoiceNameRequest{}} {
		var rows []InvoiceReview
		latest := db.Model(table).Select("MAX(id)").Where("top_up_id IN ?", ids).Group("top_up_id")
		if err := db.Model(table).Where("id IN (?)", latest).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			info := out[row.TopUpID]
			if row.Status == "pending" {
				info.State = "pending"
				info.Requested = row.Name
				info.RequestID = row.ID
			} else if row.Status == "rejected" {
				info.Reason = row.Reason
			}
			out[row.TopUpID] = info
		}
	}
	return out, nil
}

type InvoiceAction struct {
	Version  int    `json:"version"`
	Name     string `json:"name"`
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
	Evidence string `json:"evidence"`
	InvoicePayment
}

func (inv *WalletInvoice) publish(tx *gorm.DB, o TopUp, p InvoicePayment, reason string) (InvoiceRevision, error) {
	if inv.ID == 0 {
		inv.Manual = reason == "verification" || o.InvoiceReceipt != ""
		inv.TopUpID = o.Id
		inv.IssuedAt = common.GetTimestamp()
		inv.Number = fmt.Sprintf("INV-%s-%s", time.Unix(inv.IssuedAt, 0).In(time.FixedZone("SGT", 8*3600)).Format("20060102"), strings.ToUpper(strings.ReplaceAll(uuid.NewString(), "-", "")[:16]))
		if err := tx.Create(inv).Error; err != nil {
			return InvoiceRevision{}, err
		}
	}
	inv.Version++
	o.MaskOwner()
	row := InvoiceRevision{InvoiceID: inv.ID, Version: inv.Version, Number: inv.Number, IssuedAt: inv.IssuedAt, Name: inv.Name, Template: 1, Reference: o.TradeNo, Method: o.PaymentMethod, Reason: reason, InvoicePayment: p}
	if err := tx.Create(&row).Error; err != nil {
		return row, err
	}
	return row, tx.Model(inv).Updates(map[string]any{"version": inv.Version, "name": inv.Name}).Error
}

func (inv *WalletInvoice) current(tx *gorm.DB, o TopUp) (InvoiceRevision, error) {
	var row InvoiceRevision
	if err := tx.Where("invoice_id = ? AND version = ?", inv.ID, inv.Version).First(&row).Error; err != nil {
		return row, err
	}
	if inv.Manual {
		return row, nil
	}
	p, ok := o.invoicePayment()
	if ok && p != row.InvoicePayment {
		return inv.publish(tx, o, p, "payment")
	}
	if !ok {
		return row, ErrInvoiceConflict
	}
	return row, nil
}

// The top-up lock serializes first issue, review and payment changes across nodes.
func UserInvoice(ctx context.Context, user, id int, action string, name string) (InvoiceRevision, error) {
	var row InvoiceRevision
	name = strings.TrimSpace(name)
	if action != "download" && !validInvoiceText(name, 100) {
		return row, ErrInvoiceInput
	}
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var o TopUp
		if err := lockForUpdate(tx).Where("user_id = ? AND id = ?", user, id).First(&o).Error; err != nil {
			return err
		}
		if !o.invoiceEligible() {
			return ErrInvoiceConflict
		}
		var inv WalletInvoice
		err := tx.Where("top_up_id = ?", id).Find(&inv).Error
		if err != nil {
			return err
		}
		if inv.ID != 0 {
			switch action {
			case "download", "issue":
				if action == "issue" && inv.Name != name {
					return ErrInvoiceConflict
				}
				row, err = inv.current(tx, o)
				return err
			case "name":
				if inv.Name == name {
					return ErrInvoiceInput
				}
				var count int64
				if err := tx.Model(&InvoiceNameRequest{}).Where("top_up_id = ? AND status = ?", id, "pending").Count(&count).Error; err != nil {
					return err
				}
				if count != 0 {
					return ErrInvoiceConflict
				}
				return tx.Create(&InvoiceNameRequest{OldName: inv.Name, InvoiceReview: InvoiceReview{TopUpID: id, Applicant: user, Name: name, Status: "pending"}}).Error
			default:
				return ErrInvoiceConflict
			}
		}
		if action != "issue" && action != "verify" {
			return ErrInvoiceConflict
		}
		var count int64
		if err := tx.Model(&InvoiceVerificationRequest{}).Where("top_up_id = ? AND status = ?", id, "pending").Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return ErrInvoiceConflict
		}
		p, ok := o.invoicePayment()
		if !ok && action == "verify" {
			return tx.Create(&InvoiceVerificationRequest{InvoiceReview: InvoiceReview{TopUpID: id, Applicant: user, Name: name, Status: "pending"}}).Error
		}
		if !ok || action != "issue" {
			return ErrInvoiceConflict
		}
		inv.Name = name
		row, err = inv.publish(tx, o, p, "issue")
		return err
	})
	return row, err
}

func ReviewInvoice(ctx context.Context, admin, requestID int, verification bool, input InvoiceAction) error {
	if admin <= 0 || requestID <= 0 || (input.Decision != "approve" && input.Decision != "reject") {
		return ErrInvoiceInput
	}
	input.Reason = strings.TrimSpace(input.Reason)
	input.Evidence = strings.TrimSpace(input.Evidence)
	if input.Decision == "reject" && !validInvoiceText(input.Reason, 200) {
		return ErrInvoiceInput
	}
	var change InvoiceNameRequest
	var check InvoiceVerificationRequest
	var request any = &change
	review := &change.InvoiceReview
	if verification {
		request = &check
		review = &check.InvoiceReview
	}
	db := DB.WithContext(ctx)
	if err := db.First(request, requestID).Error; err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var o TopUp
		if err := lockForUpdate(tx).Where("id = ? AND user_id = ?", review.TopUpID, review.Applicant).First(&o).Error; err != nil {
			return err
		}
		if err := lockForUpdate(tx).First(request, requestID).Error; err != nil {
			return err
		}
		if review.Status != "pending" {
			return ErrInvoiceConflict
		}
		review.Reviewer = admin
		review.ReviewedAt = common.GetTimestamp()
		if input.Decision == "reject" {
			review.Status = "rejected"
			review.Reason = input.Reason
			return tx.Save(request).Error
		}
		if !o.invoiceEligible() {
			return ErrInvoiceConflict
		}
		var inv WalletInvoice
		if verification {
			if !validInvoiceText(input.Evidence, 150) || input.normalize(review.ReviewedAt) != nil || input.PaidAt < o.CreateTime {
				return ErrInvoiceInput
			}
			if p, ok := o.invoicePayment(); ok && p != input.InvoicePayment {
				return ErrInvoiceConflict
			}
			var count int64
			if err := tx.Model(&WalletInvoice{}).Where("top_up_id = ?", o.Id).Count(&count).Error; err != nil {
				return err
			}
			if count != 0 {
				return ErrInvoiceConflict
			}
			check.Evidence = input.Evidence
			check.InvoicePayment = input.InvoicePayment
			inv.Name = review.Name
			if _, err := inv.publish(tx, o, input.InvoicePayment, "verification"); err != nil {
				return err
			}
		} else {
			if err := tx.Where("top_up_id = ?", o.Id).First(&inv).Error; err != nil {
				return err
			}
			if inv.Name != change.OldName {
				return ErrInvoiceConflict
			}
			row, err := inv.current(tx, o)
			if err != nil {
				return err
			}
			inv.Name = review.Name
			if _, err := inv.publish(tx, o, row.InvoicePayment, "name"); err != nil {
				return err
			}
		}
		review.Status = "approved"
		return tx.Save(request).Error
	})
}

func SyncWalletInvoice(ctx context.Context, id int) error {
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var o TopUp
		if err := lockForUpdate(tx).First(&o, id).Error; err != nil {
			return err
		}
		var inv WalletInvoice
		if err := tx.Where("top_up_id = ?", id).Find(&inv).Error; err != nil || inv.ID == 0 {
			return err
		}
		_, err := inv.current(tx, o)
		return err
	})
}

func pendingInvoices(db *gorm.DB) *gorm.DB {
	names := db.Session(&gorm.Session{NewDB: true}).Model(&InvoiceNameRequest{}).Select("top_up_id").Where("status = ?", "pending")
	checks := db.Session(&gorm.Session{NewDB: true}).Model(&InvoiceVerificationRequest{}).Select("top_up_id").Where("status = ?", "pending")
	return db.Where("(id IN (?) OR id IN (?))", names, checks)
}

// ProcessorPayment is populated only by the verified payment callback.
type ProcessorPayment struct {
	CNY      string
	Currency string
	Paid     string
	Sandbox  bool
}

// Store the receipt in the same transaction as credit. Preserve the original
// referral inputs even when the native payment can't be used for invoicing.
func (o *TopUp) recordProcessorPayment(payments []ProcessorPayment) []string {
	if len(payments) != 1 {
		return nil
	}
	payment := payments[0]
	if payment.Sandbox {
		o.InvoiceReceipt = "sandbox"
		return []string{payment.CNY}
	}
	p := InvoicePayment{Paid: payment.Paid, Currency: payment.Currency, PaidAt: o.CompleteTime, Credits: decimal.NewFromInt(o.Amount).String()}
	if o.PaymentProvider == PaymentProviderCreem && common.QuotaPerUnit > 0 {
		p.Credits = decimal.NewFromInt(o.Amount).DivRound(decimal.NewFromFloat(common.QuotaPerUnit), 8).String()
	}
	if p.normalize(common.GetTimestamp()) == nil {
		if raw, err := common.Marshal(p); err == nil {
			o.InvoiceReceipt = string(raw)
		}
	}
	return []string{payment.CNY}
}

// Update only cumulative adjustment amounts when the gateway has no event feed.
// Keep the original payment and its evidence intact.
func AdjustInvoice(ctx context.Context, admin, id int, input InvoiceAction) error {
	input.Evidence = strings.TrimSpace(input.Evidence)
	if admin <= 0 || input.Refunded == "" || input.Held == "" || input.ChargedBack == "" || !validInvoiceText(input.Evidence, 150) {
		return ErrInvoiceInput
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var o TopUp
		if err := lockForUpdate(tx).First(&o, id).Error; err != nil {
			return err
		}
		var inv WalletInvoice
		if err := tx.Where("top_up_id = ?", id).First(&inv).Error; err != nil {
			return err
		}
		if !inv.Manual || !o.invoiceEligible() || input.Version != inv.Version {
			return ErrInvoiceConflict
		}
		row, err := inv.current(tx, o)
		if err != nil {
			return err
		}
		p := row.InvoicePayment
		p.Refunded, p.Held, p.ChargedBack = input.Refunded, input.Held, input.ChargedBack
		now := common.GetTimestamp()
		if p.normalize(now) != nil || p == row.InvoicePayment {
			return ErrInvoiceInput
		}
		old, err := decimal.NewFromString(row.Refunded)
		if err != nil {
			return err
		}
		refunded, err := decimal.NewFromString(p.Refunded)
		if err != nil || refunded.LessThan(old) {
			return ErrInvoiceInput
		}
		update := InvoiceVerificationRequest{InvoiceReview: InvoiceReview{TopUpID: id, Name: inv.Name, Reviewer: admin, ReviewedAt: now, Status: "adjusted"}, Evidence: input.Evidence, InvoicePayment: p}
		if err := tx.Create(&update).Error; err != nil {
			return err
		}
		_, err = inv.publish(tx, o, p, fmt.Sprintf("adjustment-%d", update.ID))
		return err
	})
}
