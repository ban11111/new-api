package controller

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/candidateprobe"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type candidateRow struct {
	model.CandidateModel
	Binding      model.CandidateBinding
	Revision     int64
	StaleMapping bool
}

func bindingMatches(ch model.Channel, origin, local, upstream string) bool {
	if strings.TrimRight(ch.GetBaseURL(), "/") != origin || !slices.Contains(ch.GetModels(), local) {
		return false
	}
	var m map[string]string
	if raw := ch.GetModelMapping(); raw != "" && common.UnmarshalJsonStr(raw, &m) != nil {
		return false
	}
	if m[local] != "" {
		return m[local] == upstream
	}
	return local == upstream
}

func Candidates(c *gin.Context) {
	db := model.DB.WithContext(c.Request.Context())
	var groups []model.UpstreamCandidate
	var targets []model.CandidateModel
	var bindings []model.CandidateBinding
	var channels []model.Channel
	var attempts []model.CandidateAttempt
	// Only the latest attempt and latest pass per mode belong in the overview.
	recent := db.Model(&model.CandidateAttempt{}).Select("id, row_number() over (partition by target_id, protocol, stream, (verdict = ?) order by tested_at desc, id desc) as rn", "pass")
	if db.Order("origin,name").Find(&groups).Error != nil || db.Order("model").Find(&targets).Error != nil ||
		db.Where("id IN (?)", db.Model(&model.CandidateBinding{}).Select("max(id)").Group("target_id")).Find(&bindings).Error != nil ||
		db.Select("id", "name", "base_url", "models", "model_mapping", "type", "status").Find(&channels).Error != nil ||
		db.Omit("remark", "summary", "digest").Where("id IN (?)", db.Table("(?) as ranked", recent).Select("id").Where("rn = 1")).Order("tested_at desc,id desc").Find(&attempts).Error != nil {
		common.ApiErrorT(c, "Operation failed")
		return
	}
	byGroup := map[int]model.UpstreamCandidate{}
	for _, g := range groups {
		byGroup[g.ID] = g
	}
	byChannel := map[int]model.Channel{}
	for _, ch := range channels {
		byChannel[ch.Id] = ch
	}
	byTarget := map[int]model.CandidateBinding{}
	for _, b := range bindings {
		byTarget[b.TargetID] = b
	}
	rows := make([]candidateRow, 0, len(targets))
	for _, t := range targets {
		g := byGroup[t.CandidateID]
		b := byTarget[t.ID]
		stale := b.ChannelID > 0 && !bindingMatches(byChannel[b.ChannelID], g.Origin, b.LocalModel, t.Model)
		rows = append(rows, candidateRow{t, b, max(g.ChangedAt, t.ChangedAt, b.BoundAt), stale})
	}
	common.ApiSuccess(c, gin.H{"groups": groups, "targets": rows, "attempts": attempts, "days": max(1, common.GetEnvOrDefault("UPSTREAM_RETEST_DAYS", 30))})
}

func CandidateHistory(c *gin.Context) {
	id, _ := strconv.Atoi(c.Query("target"))
	offset, _ := strconv.Atoi(c.Query("offset"))
	if id < 1 || offset < 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	var t model.CandidateModel
	var g model.UpstreamCandidate
	var attempts []model.CandidateAttempt
	db := model.DB
	if db.First(&t, id).Error != nil || db.First(&g, t.CandidateID).Error != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	root := g.ParentID
	if root == 0 {
		root = g.ID
	}
	ids := db.Model(&model.UpstreamCandidate{}).Select("id").Where("id = ? OR parent_id = ?", root, root)
	matched := db.Model(&model.CandidateModel{}).Select("id").Where("candidate_id IN (?) AND model = ?", ids, t.Model)
	if db.Where("target_id IN (?)", matched).Order("tested_at desc,id desc").Offset(offset).Limit(25).Find(&attempts).Error != nil {
		common.ApiErrorT(c, "Operation failed")
		return
	}
	common.ApiSuccess(c, attempts)
}

func EditCandidate(c *gin.Context) {
	var in struct {
		Action, Origin, Name, External, Model, Remark, LocalModel string
		Proof                                                     string
		ID, ParentID, ChannelID                                   int
		Archived                                                  bool
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20)
	if c.ShouldBindJSON(&in) != nil || in.ID < 0 || candidateSecret.MatchString(strings.Join([]string{in.Remark, in.Origin, in.Name, in.Model, in.External, in.LocalModel}, " ")) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	db := model.DB.WithContext(c.Request.Context())
	var err error
	var result *gorm.DB
	if in.Action != "add" && in.ID == 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	switch in.Action {
	case "add":
		in.ID, err = registerCandidates(c.Request.Context(), strings.TrimRight(strings.TrimSpace(in.Origin), "/"), []discovery{{Name: strings.TrimSpace(in.Name), Model: strings.TrimSpace(in.Model), External: strings.TrimSpace(in.External)}}, "manual")
		if in.ID == 0 {
			err = gorm.ErrInvalidData
		}
	case "link", "distinct":
		if in.ParentID <= 0 {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		err = model.ResolveCandidatePair(in.ID, in.ParentID, in.Action == "link")
	case "archive":
		result = db.Model(&model.UpstreamCandidate{}).Where("id = ?", in.ID).Updates(map[string]any{"archived": in.Archived, "changed_at": time.Now().UnixMilli()})
	case "remark":
		result = db.Model(&model.UpstreamCandidate{}).Where("id = ?", in.ID).Update("remark", in.Remark)
	case "attemptRemark":
		result = db.Model(&model.CandidateAttempt{}).Where("id = ?", in.ID).Update("remark", in.Remark)
	case "verify":
		if !slices.Contains([]string{"exclusive", "request", "mismatch"}, in.Proof) || strings.TrimSpace(in.Remark) == "" {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		verdict := "pass"
		if in.Proof == "mismatch" {
			verdict = "fail"
		}
		result = db.Model(&model.CandidateAttempt{}).Where("id = ? AND verdict = ?", in.ID, "unverified").Updates(map[string]any{"proof": in.Proof, "verdict": verdict, "verification": in.Remark, "verified_by": c.GetInt("id"), "verified_at": time.Now().UnixMilli()})
	case "bind":
		var t model.CandidateModel
		var g model.UpstreamCandidate
		var ch model.Channel
		if db.First(&t, in.ID).Error != nil || db.First(&g, t.CandidateID).Error != nil || in.ChannelID < 0 ||
			(in.ChannelID != 0 && (db.First(&ch, in.ChannelID).Error != nil || !bindingMatches(ch, g.Origin, in.LocalModel, t.Model))) {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		result = db.Create(&model.CandidateBinding{TargetID: t.ID, ChannelID: in.ChannelID, LocalModel: in.LocalModel, BoundAt: time.Now().UnixMilli(), Actor: c.GetInt("id")})
	default:
		err = gorm.ErrInvalidData
	}
	if err != nil || result != nil && (result.Error != nil || result.RowsAffected == 0) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	common.ApiSuccess(c, in.ID)
}

var candidateSecret = regexp.MustCompile("(?i)(bearer[[:space:]]+|sk-[a-z0-9_-]{12,}|-----BEGIN .*PRIVATE KEY|(?:api[_-]?key|access_token|authorization)[[:space:]]*[:=])")
var attemptKey = regexp.MustCompile("^[a-zA-Z0-9_.:-]{1,96}$")

type testEvidence struct {
	Origin, Group, Model             string
	TargetID                         int
	Protocol                         string
	Stream                           bool
	TestedAt, Revision, LatencyMS    int64
	RequestID, Proof, Reason, Remark string
	FormatOK, AnswerOK, Complete     bool
}

func storeEvidence(e testEvidence, source string, actor, binding int) (string, int) {
	now := time.Now().UnixMilli()
	if e.TargetID <= 0 || e.TestedAt <= 0 || e.TestedAt > now+60000 || e.Revision < 0 || e.Revision > now || e.LatencyMS < 0 || !attemptKey.MatchString(e.RequestID) ||
		!slices.Contains([]string{"chat", "messages", "responses", "gemini", "images", "embeddings"}, e.Protocol) ||
		!slices.Contains([]string{"", "exclusive", "request", "mismatch"}, e.Proof) ||
		!slices.Contains([]string{"", "timeout", "http", "network", "invalid", "answer", "interrupted", "empty", "group"}, e.Reason) ||
		candidateSecret.MatchString(e.RequestID+" "+e.Remark) {
		return "invalid", 0
	}
	var t model.CandidateModel
	if err := model.DB.First(&t, e.TargetID).Error; err != nil {
		return "invalid", 0
	}
	raw, _ := common.Marshal(e)
	a := model.CandidateAttempt{
		TargetID: e.TargetID, Protocol: e.Protocol, Stream: e.Stream, TestedAt: e.TestedAt,
		Source: source, RequestID: e.RequestID, Revision: e.Revision, BindingID: binding,
		Actor: actor, ReceivedAt: now, LatencyMS: e.LatencyMS, FormatOK: e.FormatOK,
		AnswerOK: e.AnswerOK, Complete: e.Complete, Proof: e.Proof, Reason: e.Reason,
		Remark: e.Remark, Digest: fmt.Sprintf("%x", common.Sha256Raw(raw)),
	}
	a.Verdict = "fail"
	switch {
	case e.Reason != "":
	case e.Proof == "mismatch":
		a.Reason = "group"
	case !e.FormatOK:
		a.Reason = "invalid"
	case e.Stream && !e.Complete:
		a.Reason = "interrupted"
	case !e.AnswerOK:
		a.Reason = "answer"
	case e.Proof == "":
		a.Verdict = "unverified"
	default:
		a.Verdict = "pass"
	}
	a.Summary = fmt.Sprintf("format=%t answer=%t complete=%t", a.FormatOK, a.AnswerOK, a.Complete)
	status, err := model.RecordCandidateAttempt(&a)
	if err != nil {
		return "error", 0
	}
	return status, a.ID
}

func ImportCandidateTests(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20)
	var batch []testEvidence
	if c.ShouldBindJSON(&batch) != nil || len(batch) == 0 || len(batch) > 200 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	results := make([]gin.H, 0, len(batch))
	for _, e := range batch {
		// Portable batches use the original public group name. Never guess across names.
		if e.Origin != "" || e.Group != "" || e.Model != "" {
			if e.TargetID != 0 || e.Origin == "" || e.Group == "" || !upstreamID.MatchString(e.Model) {
				results = append(results, gin.H{"status": "invalid", "id": 0})
				continue
			}
			var target model.CandidateModel
			group := model.DB.Model(&model.UpstreamCandidate{}).Select("id").Where("origin = ? AND identity = ?", e.Origin, "name:"+e.Group)
			if err := model.DB.Where("candidate_id IN (?) AND model = ?", group, e.Model).Take(&target).Error; err == nil {
				e.TargetID = target.ID
			}
		}
		status, id := storeEvidence(e, "direct", c.GetInt("id"), 0)
		results = append(results, gin.H{"status": status, "id": id})
	}
	common.ApiSuccess(c, results)
}

// RunCandidateTest accepts only a pre-bound channel, never a destination or key from the browser.
func RunCandidateTest(c *gin.Context) {
	var in struct {
		TargetID int
		Protocol string
		Stream   bool
	}
	if c.ShouldBindJSON(&in) != nil || in.TargetID <= 0 || !slices.Contains([]string{"chat", "messages", "responses"}, in.Protocol) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	var t model.CandidateModel
	var g model.UpstreamCandidate
	var b model.CandidateBinding
	var ch model.Channel
	db := model.DB
	if db.First(&t, in.TargetID).Error != nil || db.First(&g, t.CandidateID).Error != nil || g.Archived ||
		db.Where("target_id = ?", t.ID).Last(&b).Error != nil || b.ChannelID <= 0 ||
		db.First(&ch, b.ChannelID).Error != nil || ch.Status != common.ChannelStatusEnabled || ch.Key == "" || ch.PlatformOrigin() != g.Origin ||
		!bindingMatches(ch, g.Origin, b.LocalModel, t.Model) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	e := testEvidence{TargetID: t.ID, Protocol: in.Protocol, Stream: in.Stream, TestedAt: time.Now().UnixMilli(), Revision: max(g.ChangedAt, t.ChangedAt, b.BoundAt), RequestID: common.GetUUID()}
	r := candidateprobe.Run(c.Request.Context(), service.NewWalletHTTPClient(), g.Origin, ch.Key, t.Model, e.Protocol, e.Stream)
	e.FormatOK, e.AnswerOK, e.Complete, e.LatencyMS, e.Reason = r.FormatOK, r.AnswerOK, r.Complete, r.LatencyMS, r.Reason
	// A local mapping alone cannot attest to the upstream pool.
	status, id := storeEvidence(e, "gateway", c.GetInt("id"), b.ID)
	if status != "created" {
		common.ApiErrorT(c, "Operation failed")
		return
	}
	common.ApiSuccess(c, id)
}
