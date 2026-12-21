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
// The normalized actual_cost is the final Sixoner debit in account units,
// not the client's price, the nominal USD price or an aggregate balance delta.
var statementAmount = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})([.][0-9]{1,8})?$`)

type sixonerCharge struct {
	ref           string
	input, output int
	cost          decimal.Decimal
}

func (b sixonerCharge) adjustment(log model.Log) (*managedMarginAdjustment, error) {
	var data struct {
		Source string `json:"billing_source"`
		Admin  struct {
			Attempts []shadowPurchase `json:"purchase_attempts"`
			Sale     shadowSale       `json:"customer_ledger"`
		} `json:"admin_info"`
	}
	if common.UnmarshalJsonStr(log.Other, &data) != nil || data.Source != BillingSourceWallet || len(data.Admin.Attempts) != 1 {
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

func (b sixonerCharge) quota(log model.Log) (int, error) {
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

func readSixonerStatement(r io.Reader) ([]sixonerCharge, error) {
	reader := csv.NewReader(r)
	header, err := reader.Read()
	if err != nil || len(header) != 5 || strings.TrimPrefix(header[0], "\ufeff") != "request_id" || header[1] != "model" || header[2] != "input_tokens" || header[3] != "output_tokens" || header[4] != "actual_cost" {
		return nil, model.ErrStatementReview
	}
	var rows []sixonerCharge
	seen := map[string]sixonerCharge{}
	for {
		row, err := reader.Read()
		if err == io.EOF && len(rows) > 0 {
			return rows, nil
		}
		if err != nil || row[1] != "gemini-4-neon" || !statementAmount.MatchString(row[4]) {
			return nil, model.ErrStatementReview
		}
		id, e1 := uuid.Parse(row[0])
		i, e2 := strconv.Atoi(row[2])
		o, e3 := strconv.Atoi(row[3])
		cost, e4 := decimal.NewFromString(row[4])
		if e1 != nil || id == uuid.Nil || id.String() != row[0] || e2 != nil || e3 != nil || e4 != nil || i <= 0 || o <= 0 || i > common.MaxQuota-o || !cost.IsPositive() {
			return nil, model.ErrStatementReview
		}
		b := sixonerCharge{row[0], i, o, cost}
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

func sixonerProcurementValid() bool {
	// The current Sixoner account is procured at CNY 1 per provider unit.
	// A changed provider or conversion needs a new invoice mapping.
	dir := os.Getenv("TEXT_BILLING_SHADOW_DIR")
	var rules map[int]struct {
		Origin string
		Unit   float64
	}
	raw, err := os.ReadFile(filepath.Join(dir, "procurement.json"))
	return dir != "" && err == nil && common.Unmarshal(raw, &rules) == nil && rules[48].Origin == "https://sixoner.ai" && rules[48].Unit == 1
}

func processSixonerStatement(path string) error {
	if !sixonerProcurementValid() {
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
	rows, err := readSixonerStatement(f)
	if err != nil {
		return err
	}
	var review int
	for _, b := range rows {
		if err := model.ReconcileSixoner(b.ref, b.cost.String(), b.quota); err != nil {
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
				if err := processSixonerStatement(path); err != nil {
					suffix = ".review"
					queueTextAlert("🟠 补差账单待复核 · Sixoner #48\n请核查归档账单和对账日志", 15*time.Minute)
				}
				if err := os.Rename(path, path+"."+common.NewRequestId()+suffix); err != nil && !os.IsNotExist(err) {
					common.SysError("Sixoner statement archive failed")
				}
			}
			time.Sleep(time.Minute)
		}
	}()
}
