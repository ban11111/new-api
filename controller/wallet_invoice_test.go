package controller

import (
	"fmt"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestWalletInvoice(t *testing.T) {
	forEachPaymentDatabase(t, []any{&model.TopUp{}, &model.User{}, &model.Log{}}, func(t *testing.T, db *gorm.DB) {
		ctx := t.Context()
		now := common.GetTimestamp()
		order := model.TopUp{UserId: 33, Status: common.TopUpStatusSuccess, PaymentMethod: "stripe", PaymentProvider: "stripe", TradeNo: "fde_live_stripe_abc", CreateTime: now - 86400*40, CompleteTime: now - 86400*39, Amount: 100, Money: 100, PrincipalQuota: 1000, VIPSnapshot: `{"fde_checkout_session":"cs_live_fixture"}`}
		require.NoError(t, db.Create(&order).Error)
		for range 2 {
			require.NoError(t, db.AutoMigrate(&model.WalletInvoice{}, &model.InvoiceRevision{}, &model.InvoiceNameRequest{}, &model.InvoiceVerificationRequest{}))
		}
		_, err := model.UserInvoice(ctx, 34, order.Id, "issue", "Other")
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		if db.Dialector.Name() == "postgres" {
			var wg sync.WaitGroup
			for range 3 {
				wg.Go(func() { _, err := model.UserInvoice(ctx, 33, order.Id, "issue", "甲公司"); assert.NoError(t, err) })
			}
			wg.Wait()
		}
		first, err := model.UserInvoice(ctx, 33, order.Id, "issue", "甲公司")
		require.NoError(t, err)
		assert.Equal(t, 1, first.Version)
		_, err = model.UserInvoice(ctx, 33, order.Id, "issue", "B")
		require.ErrorIs(t, err, model.ErrInvoiceConflict)
		_, err = model.UserInvoice(ctx, 33, order.Id, "name", "B")
		require.NoError(t, err)
		_, err = model.UserInvoice(ctx, 33, order.Id, "name", "C")
		require.ErrorIs(t, err, model.ErrInvoiceConflict)
		summaries, err := model.InvoiceSummaries(ctx, []*model.TopUp{&order})
		require.NoError(t, err)
		req := summaries[order.Id]
		require.Equal(t, "pending", req.State)
		require.NoError(t, db.Model(&order).Update("vip_snapshot", `{"fde_checkout_session":"cs_live_fixture","fde_changes":{"re_1":{"fen":2000,"status":"succeeded"}},"fde_reversed_fen":2000}`).Error)
		second, err := model.UserInvoice(ctx, 33, order.Id, "download", "")
		require.NoError(t, err)
		assert.Equal(t, "甲公司", second.Name)
		assert.Equal(t, "20.00", second.Refunded)
		assert.Equal(t, 2, second.Version)
		approve := model.InvoiceAction{Decision: "approve"}
		require.NoError(t, model.ReviewInvoice(ctx, 1, req.RequestID, false, approve))
		require.ErrorIs(t, model.ReviewInvoice(ctx, 1, req.RequestID, false, approve), model.ErrInvoiceConflict)
		third, err := model.UserInvoice(ctx, 33, order.Id, "download", "")
		require.NoError(t, err)
		assert.Equal(t, "B", third.Name)
		assert.Equal(t, "20.00", third.Refunded)
		assert.Equal(t, 3, third.Version)
		assert.Equal(t, first.Number, third.Number)
		for _, user := range []int{33, 34} {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest("GET", "/", nil)
			c.Set("id", user)
			c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(order.Id)}}
			WalletInvoice("download")(c)
			if user == 34 {
				assert.Equal(t, 404, w.Code)
				continue
			}
			require.Equal(t, 200, w.Code)
			assert.True(t, len(w.Body.Bytes()) > 5 && string(w.Body.Bytes()[:5]) == "%PDF-")
			assert.Contains(t, w.Header().Get("Content-Disposition"), "Rev3.pdf")
		}
		legacy := model.TopUp{UserId: 33, Status: "success", PaymentProvider: "epay", PaymentMethod: "card", TradeNo: "USR33NOold", Amount: 50, CreateTime: now - 3600}
		require.NoError(t, db.Create(&legacy).Error)
		_, err = model.UserInvoice(ctx, 33, legacy.Id, "issue", "A")
		require.ErrorIs(t, err, model.ErrInvoiceConflict)
		_, err = model.UserInvoice(ctx, 33, legacy.Id, "verify", "A")
		require.NoError(t, err)
		summaries, err = model.InvoiceSummaries(ctx, []*model.TopUp{&legacy})
		require.NoError(t, err)
		check := summaries[legacy.Id].RequestID
		require.ErrorIs(t, model.ReviewInvoice(ctx, 1, check, true, approve), model.ErrInvoiceInput)
		approve.InvoicePayment = model.InvoicePayment{Currency: "USD", Paid: "10.25", PaidAt: now - 60, Credits: "50"}
		approve.Evidence = "processor reference"
		require.NoError(t, model.ReviewInvoice(ctx, 1, check, true, approve))
		row, err := model.UserInvoice(ctx, 33, legacy.Id, "download", "")
		require.NoError(t, err)
		assert.Equal(t, "10.25", row.Paid)
		assert.Equal(t, "USR***NOold", row.Reference)
		summaries, err = model.InvoiceSummaries(ctx, []*model.TopUp{&legacy})
		require.NoError(t, err)
		require.NotNil(t, summaries[legacy.Id].Payment)
		adjust := model.InvoiceAction{Version: 1, Evidence: "dispute-001", InvoicePayment: model.InvoicePayment{Held: "5.00", Refunded: "0", ChargedBack: "0"}}
		require.NoError(t, model.AdjustInvoice(ctx, 1, legacy.Id, adjust))
		require.ErrorIs(t, model.AdjustInvoice(ctx, 1, legacy.Id, adjust), model.ErrInvoiceConflict)
		adjust.Version = 2
		adjust.Refunded = "10.25"
		require.ErrorIs(t, model.AdjustInvoice(ctx, 1, legacy.Id, adjust), model.ErrInvoiceInput)
		adjust.Held = "0"
		require.NoError(t, model.AdjustInvoice(ctx, 1, legacy.Id, adjust))
		row, err = model.UserInvoice(ctx, 33, legacy.Id, "download", "")
		require.NoError(t, err)
		assert.Equal(t, "10.25", row.Refunded)
		assert.Equal(t, "0.00", row.Held)
		assert.Equal(t, 3, row.Version)
		require.NoError(t, db.Model(&order).Update("vip_snapshot", `{"fde_checkout_session":"cs_live_fixture","fde_changes":{"re_1":{"fen":2000,"status":"succeeded"}},"fde_reversed_fen":2000,"fde_held_fen":8000}`).Error)
		require.NoError(t, model.SyncWalletInvoice(ctx, order.Id))
		require.NoError(t, model.SyncWalletInvoice(ctx, order.Id))
		row, err = model.UserInvoice(ctx, 33, order.Id, "download", "")
		require.NoError(t, err)
		assert.Equal(t, "80.00", row.Held)
		assert.Equal(t, 4, row.Version)
		require.NoError(t, db.Model(&order).Update("vip_snapshot", `{"fde_checkout_session":"cs_live_fixture","fde_changes":{"re_1":{"fen":2000,"status":"succeeded"}},"fde_reversed_fen":10000}`).Error)
		row, err = model.UserInvoice(ctx, 33, order.Id, "download", "")
		require.NoError(t, err)
		assert.Equal(t, "80.00", row.ChargedBack)
		assert.Equal(t, "20.00", row.Refunded)
		assert.Equal(t, 5, row.Version)
		_, err = model.UserInvoice(ctx, 33, order.Id, "name", "Revised")
		require.NoError(t, err)
		summaries, err = model.InvoiceSummaries(ctx, []*model.TopUp{&order})
		require.NoError(t, err)
		reject := model.InvoiceAction{Decision: "reject", Reason: "Incorrect name"}
		require.NoError(t, model.ReviewInvoice(ctx, 1, summaries[order.Id].RequestID, false, reject))
		summaries, err = model.InvoiceSummaries(ctx, []*model.TopUp{&order})
		require.NoError(t, err)
		assert.Equal(t, "Incorrect name", summaries[order.Id].Reason)
		assert.Equal(t, 5, summaries[order.Id].Version)
		assert.Equal(t, "B", summaries[order.Id].Name)

		user := model.User{Username: "native-payment", AffCode: "arc"}
		require.NoError(t, db.Create(&user).Error)
		for _, sandbox := range []bool{false, true} {
			purchase := model.TopUp{UserId: user.Id, Amount: 10, Money: 10, PrincipalQuota: 1000, TradeNo: fmt.Sprintf("native-%v", sandbox), PaymentProvider: "epay", Status: "pending", VIPSnapshot: "{}"}
			require.NoError(t, db.Create(&purchase).Error)
			receipt := processorPayment("1025", "USD", true)
			receipt.Sandbox = sandbox
			_, err = model.RechargeEpay(purchase.TradeNo, "card", "", receipt)
			require.NoError(t, err)
			row, err = model.UserInvoice(ctx, user.Id, purchase.Id, "issue", "Example Ltd")
			if sandbox {
				require.ErrorIs(t, err, model.ErrInvoiceConflict)
				continue
			}
			require.NoError(t, err)
			assert.Equal(t, "USD", row.Currency)
			assert.Equal(t, "10.25", row.Paid)
		}

	})
}
