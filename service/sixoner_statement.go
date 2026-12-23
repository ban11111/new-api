package service

import (
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Only finalized, operator-verified statements belong in this private inbox.
// The normalized actual_cost is the final supplier debit in account units,
// not the client's price, the nominal USD price or an aggregate balance delta.
var statementAmount = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})([.][0-9]{1,8})?$`)

type statementCharge struct {
	ref           string
	input, output int
	cost          decimal.Decimal
}

func (b statementCharge) adjustment(log model.Log) (*managedMarginAdjustment, error) {
	var data struct {
		Source string `json:"billing_source"`
		Admin  struct {
			Attempts []shadowPurchase `json:"purchase_attempts"`
			Sale     shadowSale       `json:"customer_ledger"`
		} `json:"admin_info"`
	}
	if log.Quota <= 0 || common.UnmarshalJsonStr(log.Other, &data) != nil || data.Source != BillingSourceWallet || len(data.Admin.Attempts) != 1 {
		return nil, model.ErrStatementReview
	}
	sale, p := data.Admin.Sale, data.Admin.Attempts[0]
	a := sale.ManagedMargin
	if a == nil {
		return nil, model.ErrStatementReview
	}
	target, ok := a.target()
	if !ok || !a.Reconcile || a.QuotaPerUnit != 500000 || a.CNYPerUnit != managedCNYPerUnit || a.CollectionRate != collectionRate || a.TargetMargin != target ||
		a.FinalQuota != log.Quota || sale.SettledQuota == nil || *sale.SettledQuota != log.Quota || sale.Status != "settled" || sale.OverLimit || sale.Review != "" ||
		sale.NativeInput == nil || sale.NativeInput.Reported != b.input || sale.NativeInput.excessTokens() <= 0 ||
		p.Channel != 48 || p.Attempt != 0 || p.Failed || p.RequestIDHeader != "X-Request-Id" || p.UpstreamRequestID != b.ref ||
		!p.Usage.valid() || p.Usage.Estimated || p.Usage.Input != b.input || p.Usage.Output != b.output ||
		log.PromptTokens != b.input || log.CompletionTokens != b.output {
		return nil, model.ErrStatementReview
	}
	return a, nil
}

func (b statementCharge) quota(log model.Log) (int, error) {
	a, err := b.adjustment(log)
	if err != nil {
		return 0, err
	}
	tools, err := decimal.NewFromString(a.ToolQuota)
	if err != nil || tools.IsNegative() {
		return 0, model.ErrStatementReview
	}
	target, clamp := common.QuotaFromDecimalChecked(a.tokenQuota(b.cost).Add(tools))
	if clamp != nil {
		return 0, model.ErrStatementReview
	}
	return target, nil
}

func readTextStatement(r io.Reader, channel int) ([]statementCharge, error) {
	reader := csv.NewReader(r)
	header, err := reader.Read()
	name := "gemini-4-neon"
	if channel == 15 {
		// A separate, explicit format prevents old CSV files or aggregate totals
		// from being mistaken for verified, uncached Kumo statement rows.
		name = "gemini-4-hydrogen"
		if len(header) != 8 || header[5] != "cache_read_tokens" || header[6] != "cache_write_tokens" || header[7] != "finalized" {
			return nil, model.ErrStatementReview
		}
	} else if len(header) != 5 {
		return nil, model.ErrStatementReview
	}
	if err != nil || strings.TrimPrefix(header[0], "\ufeff") != "request_id" || header[1] != "model" || header[2] != "input_tokens" || header[3] != "output_tokens" || header[4] != "actual_cost" {
		return nil, model.ErrStatementReview
	}
	var rows []statementCharge
	seen := map[string]statementCharge{}
	for {
		row, err := reader.Read()
		if err == io.EOF && len(rows) > 0 {
			return rows, nil
		}
		if err != nil || row[1] != name || channel == 15 && (row[5] != "0" || row[6] != "0" || row[7] != "true") || !statementAmount.MatchString(row[4]) {
			return nil, model.ErrStatementReview
		}
		id, e1 := uuid.Parse(row[0])
		i, e2 := strconv.Atoi(row[2])
		o, e3 := strconv.Atoi(row[3])
		cost, e4 := decimal.NewFromString(row[4])
		if e1 != nil || id == uuid.Nil || id.String() != row[0] || e2 != nil || e3 != nil || e4 != nil || i <= 0 || o <= 0 || i > common.MaxQuota-o || !cost.IsPositive() {
			return nil, model.ErrStatementReview
		}
		b := statementCharge{row[0], i, o, cost}
		if prior, ok := seen[b.ref]; ok {
			if prior.input != i || prior.output != o || !prior.cost.Equal(cost) {
				return nil, model.ErrStatementReview
			}
			continue
		}
		seen[b.ref] = b
		rows = append(rows, b)
	}
}

func statementProcurementValid(channel int) bool {
	// Each supported account is procured at CNY 1 per provider unit.
	// A changed provider or conversion needs a new invoice mapping.
	dir := os.Getenv("TEXT_BILLING_SHADOW_DIR")
	var rules map[int]struct {
		Origin string
		Unit   float64
	}
	raw, err := os.ReadFile(filepath.Join(dir, "procurement.json"))
	return dir != "" && err == nil && common.Unmarshal(raw, &rules) == nil && rules[channel].Unit == 1 &&
		((channel == 48 || channel == 26) && rules[channel].Origin == "https://sixoner.ai" || channel == 15 && rules[channel].Origin == "https://kumoapi.com")
}

func processTextStatement(path string) error {
	channel := 48
	if strings.HasPrefix(filepath.Base(path), "kumo-15-") {
		channel = 15
	}
	if !statementProcurementValid(channel) {
		return model.ErrStatementReview
	}
	stat, err := os.Lstat(path)
	if err != nil || !stat.Mode().IsRegular() || stat.Mode().Perm()&0077 != 0 || stat.Size() > 8<<20 {
		return model.ErrStatementReview
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(stat, current) {
		return model.ErrStatementReview
	}
	rows, err := readTextStatement(f, channel)
	if err != nil {
		return err
	}
	var review int
	for _, b := range rows {
		if _, err := model.ReconcileTextStatement(channel, b.ref, b.cost.String(), b.input, b.output, func(row model.Log) (int, error) {
			if !textProbeEnabled(row.UserId, row.TokenId) {
				return 0, model.ErrStatementReview
			}
			if channel == 48 {
				return b.quota(row)
			}
			var d disconnectInvoice
			if !statementProcurementValid(15) || common.UnmarshalJsonStr(row.Other, &d) != nil || row.CreatedAt <= 0 || row.CreatedAt > time.Now().Add(-15*time.Minute).Unix() {
				return 0, model.ErrStatementReview
			}
			return d.quota(row, b, true)
		}); err != nil {
			review++
		}
	}
	if review != 0 {
		return fmt.Errorf("%d statement rows require review", review)
	}
	return nil
}

// StartSixonerStatements is opt-in. Publish completed files by atomic rename;
// never use the relay upload directory or read a browser session on the server.
func StartSixonerStatements() {
	dir := os.Getenv("SIXONER_STATEMENT_DIR")
	// A rolling deployment retains its original master. Only a designated
	// worker may poll the read API. Never import CSVs on a worker.
	if !common.IsMasterNode {
		if os.Getenv("SIXONER_USAGE_WORKER") != "true" {
			return
		}
		dir = ""
	}
	if dir == "" && os.Getenv("SIXONER_READ_KEY_FILE") == "" {
		return
	}
	if model.DB != model.LOG_DB || common.BatchUpdateEnabled || !common.UsingMainDatabase(common.DatabaseTypePostgreSQL) || !common.LogConsumeEnabled {
		common.SysError("Sixoner reconciliation disabled: incompatible accounting configuration")
		return
	}
	if dir != "" {
		stat, err := os.Lstat(dir)
		if err != nil || !filepath.IsAbs(dir) || !stat.IsDir() || stat.Mode().Perm()&0077 != 0 {
			common.SysError("Sixoner statement import disabled: unsafe directory")
			return
		}
	}
	// Preview alone must neither start the CSV importer nor change the database.
	if dir != "" || os.Getenv("SIXONER_USAGE_MODE") == "apply" {
		if err := model.DB.AutoMigrate(&model.TextAdjustment{}); err != nil {
			common.SysError("Sixoner adjustment ledger unavailable")
			return
		}
	}
	startSixonerUsage()
	if dir == "" {
		return
	}
	go func() {
		for {
			files, err := os.ReadDir(dir)
			if err != nil {
				common.SysError("Sixoner statement inbox unavailable")
			}
			for _, file := range files {
				if !strings.HasSuffix(file.Name(), ".csv") || !file.Type().IsRegular() {
					continue
				}
				path := filepath.Join(dir, file.Name())
				suffix := ".done"
				if err := processTextStatement(path); err != nil {
					suffix = ".review"
					queueTextAlert("🟠 补差账单待复核\n请核查归档账单和对账日志", 15*time.Minute)
				}
				if err := os.Rename(path, path+"."+common.NewRequestId()+suffix); err != nil && !os.IsNotExist(err) {
					common.SysError("Sixoner statement archive failed")
				}
			}
			time.Sleep(time.Minute)
		}
	}()
}
