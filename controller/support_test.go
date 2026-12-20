package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSupportTickets(t *testing.T) {
	forEachPaymentDatabase(t, []any{&model.SupportTicket{}, &model.TicketMessage{}, &model.TopUp{}}, func(t *testing.T, db *gorm.DB) {
		snapshot, err := common.Marshal(model.FDEOrderSnapshot{SessionID: "fixture"})
		require.NoError(t, err)
		o := model.TopUp{FixedAmounts: true, UserId: 7, Amount: 99, TradeNo: "fde_live_stripe_123", PaymentMethod: model.PaymentMethodStripe, PaymentProvider: model.PaymentProviderStripe, Status: common.TopUpStatusSuccess, VIPSnapshot: string(snapshot)}
		require.NoError(t, db.Create(&o).Error)
		_, err = model.WriteTicket(7, 0, false, "issue", "hello")
		require.ErrorIs(t, err, model.ErrTicketUnavailable)
		o.Id, o.Amount, o.TradeNo = 0, 1, "fde_live_stripe_456"
		require.NoError(t, db.Create(&o).Error)
		ticket, err := model.WriteTicket(7, 0, false, "issue", "hello")
		require.NoError(t, err)
		_, err = model.WriteTicket(8, ticket.ID, false, "", "unauthorized")
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		answer, err := model.WriteTicket(1, ticket.ID, true, "", "answer")
		require.NoError(t, err)
		require.Equal(t, "answered", answer.Status)
		require.NoError(t, db.Delete(&o).Error)
		_, err = model.WriteTicket(7, ticket.ID, false, "", "thanks")
		require.NoError(t, err)
		_, err = model.WriteTicket(7, ticket.ID, false, "", "")
		require.NoError(t, err)
		_, err = model.WriteTicket(1, ticket.ID, true, "", "after close")
		require.ErrorIs(t, err, model.ErrTicketUnavailable)
		var count int64
		require.NoError(t, db.Model(&model.TicketMessage{}).Where("ticket_id = ?", ticket.ID).Count(&count).Error)
		require.Equal(t, int64(3), count)
	})
}
