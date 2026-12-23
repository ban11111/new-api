package service

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/tidwall/gjson"
)

const recoveryTTL = 10 * time.Minute
const recoveryQueue = "image:expire"
const recoveryBucket = "starlace-image-recovery"
const recoveryContext = "image:recovery"
const maxRecoveryBytes = 64 << 20

type recoveryStore struct {
	saveOutputs bool
	base        string
	auth        aws.Credentials
	client      *http.Client
	cache       *redis.Client
}

var recovery *recoveryStore

func StartImageRecovery() {
	account := os.Getenv("IMAGE_R2_ACCOUNT")
	if account == "" {
		return
	}
	auth := aws.Credentials{AccessKeyID: os.Getenv("IMAGE_R2_ACCESS_KEY"), SecretAccessKey: os.Getenv("IMAGE_R2_SECRET_KEY")}
	if !regexp.MustCompile("^[a-f0-9]{32}$").MatchString(account) || !auth.HasKeys() || common.RDB == nil {
		common.FatalLog("invalid image recovery configuration")
		return
	}
	// Keep deletion and in-flight request coordination running even while
	// result storage is paused. Previously issued results expire normally.
	recovery = &recoveryStore{
		saveOutputs: os.Getenv("IMAGE_RECOVERY_ENABLED") == "true",
		base:        "https://" + account + ".r2.cloudflarestorage.com/" + recoveryBucket + "/",
		auth:        auth, cache: common.RDB,
		client: &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
	go func(s *recoveryStore) {
		for range time.Tick(5 * time.Second) {
			s.cleanup()
		}
	}(recovery)
}

func (s *recoveryStore) object(method, key string, data []byte) ([]byte, error) {
	req, err := http.NewRequest(method, s.base+key, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	req.Header.Set("X-Amz-Content-Sha256", hash)
	if err = v4.NewSigner().SignHTTP(req.Context(), s.auth, req, hash, "s3", "auto", now); err != nil {
		return nil, err
	}
	if method != "DELETE" {
		op, limit := "A", int64(800000)
		if method == "GET" {
			op, limit = "B", 8000000
		}
		month := now.Format("200601")
		k := "image:ops:" + month + op
		n, e := s.cache.Incr(context.Background(), k).Result()
		if e != nil {
			return nil, e
		}
		if n == 1 {
			s.cache.Expire(context.Background(), k, 35*24*time.Hour)
		}
		if n == limit || n > limit && n%10000 == 0 {
			queueTextAlert("🟠 R2 图片 "+month+" "+op+" 类请求已达免费额度的 80%", 24*time.Hour)
		}
	}
	res, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return nil, errors.New("image storage request failed")
	}
	return io.ReadAll(io.LimitReader(res.Body, maxRecoveryBytes+64))
}

// Register deletion before PUT. Only ciphertext reaches R2. The decryption key
// lives in the expiring Redis index, never in the log or the object name.
var reserveObject = redis.NewScript(`
redis.call('zadd',KEYS[1],ARGV[1],ARGV[2])
local size=redis.call('incrby',KEYS[2],ARGV[3])
local peak=tonumber(redis.call('hget',KEYS[3],ARGV[4]) or '0')
if size>peak then
 redis.call('hset',KEYS[3],ARGV[4],size)
 redis.call('hincrby',KEYS[3],'sum',size-peak)
 redis.call('expire',KEYS[3],3024000)
end
return size
`)
var releaseObject = redis.NewScript(`
if redis.call('zrem',KEYS[1],ARGV[1])==1 then
 redis.call('decrby',KEYS[2],ARGV[2])
end
return 1
`)

func (s *recoveryStore) cleanup() {
	ctx := context.Background()
	keys, err := s.cache.ZRangeByScore(ctx, recoveryQueue, &redis.ZRangeBy{Min: "-inf", Max: strconv.FormatInt(time.Now().Unix(), 10), Count: 100}).Result()
	if err != nil {
		common.SysError("image cleanup index unavailable")
		return
	}
	for _, key := range keys {
		if !s.cache.SetNX(ctx, "image:clean:"+key, 1, time.Minute).Val() {
			continue
		}
		if _, err = s.object("DELETE", key, nil); err != nil {
			queueTextAlert("🟠 R2 图片清理失败，正在重试", time.Hour)
			continue
		}
		_, size, ok := strings.Cut(key, "_")
		if ok {
			releaseObject.Run(ctx, s.cache, []string{recoveryQueue, "image:bytes"}, key, size)
		}
	}
}

type imageRecord struct {
	Objects              []string
	Secret               []byte
	Created, Expires     int64
	ItemID, Action, Size string
}
type imageRecovery struct {
	store                  *recoveryStore
	claim, owner, index    string
	record                 imageRecord
	images                 []string
	agent, edit, generated bool
	socket                 func(string, gin.H)
}

func recoveryIndex(uid int, id string) string { return fmt.Sprintf("image:result:%d:%s", uid, id) }
func currentRecovery(c *gin.Context) *imageRecovery {
	v, _ := c.Get(recoveryContext)
	r, _ := v.(*imageRecovery)
	return r
}

// Codex can reserialize maps on reconnect. Sort only object members, keeping
// array order and raw scalars (including large integers and embedded images).
// Ambiguous duplicate keys or excessive nesting retain exact-byte matching.
func imageRequestDigest(raw []byte) [sha256.Size]byte {
	if !gjson.ValidBytes(raw) {
		return sha256.Sum256(raw)
	}
	var buf bytes.Buffer
	buf.Grow(len(raw))
	if !writeImageJSON(&buf, gjson.ParseBytes(raw), 0) {
		return sha256.Sum256(raw)
	}
	return sha256.Sum256(buf.Bytes())
}

func writeImageJSON(buf *bytes.Buffer, value gjson.Result, depth int) bool {
	if depth > 64 {
		return false
	}
	switch {
	case value.IsObject():
		type member struct{ key, value gjson.Result }
		var members []member
		value.ForEach(func(k, v gjson.Result) bool {
			members = append(members, member{k, v})
			return true
		})
		slices.SortFunc(members, func(a, b member) int { return strings.Compare(a.key.Str, b.key.Str) })
		buf.WriteByte('{')
		for i, m := range members {
			if i > 0 {
				if members[i-1].key.Str == m.key.Str {
					return false
				}
				buf.WriteByte(',')
			}
			buf.WriteString(m.key.Raw)
			buf.WriteByte(':')
			if !writeImageJSON(buf, m.value, depth+1) {
				return false
			}
		}
		buf.WriteByte('}')
	case value.IsArray():
		buf.WriteByte('[')
		first, valid := true, true
		value.ForEach(func(_, v gjson.Result) bool {
			if !first {
				buf.WriteByte(',')
			}
			first = false
			valid = writeImageJSON(buf, v, depth+1)
			return valid
		})
		if !valid {
			return false
		}
		buf.WriteByte(']')
	default:
		buf.WriteString(value.Raw)
	}
	return true
}

// BeginImageRecovery runs before quota reservation. A second node must never
// start another paid attempt while the owner is still generating or saving.
func BeginImageRecovery(c *gin.Context, info *relaycommon.RelayInfo, socket func(string, gin.H)) (func(), bool) {
	if recovery == nil || info.UserId <= 0 || info.IsChannelTest {
		return nil, false
	}
	r := &imageRecovery{socket: socket, store: recovery, owner: info.RequestId, index: recoveryIndex(info.UserId, info.RequestId), edit: strings.HasSuffix(c.Request.URL.Path, "/edits")}
	switch request := info.Request.(type) {
	case *dto.ImageRequest:
		if !strings.HasPrefix(info.OriginModelName, "gpt-image-") {
			return nil, false
		}
	case *dto.OpenAIResponsesRequest:
		if !strings.HasPrefix(info.OriginModelName, "gpt-") || !gjson.GetBytes(request.Tools, `#(type=="image_generation")`).Exists() {
			return nil, false
		}
		r.agent = true
	default:
		return nil, false
	}
	id := c.GetHeader("Idempotency-Key")
	if id == "" && r.agent {
		// A WebSocket handshake ID may span many turns. Prefer the per-turn
		// identifier carried by Codex, paired with the complete request digest.
		id = gjson.GetBytes(info.Request.(*dto.OpenAIResponsesRequest).ClientMetadata, "turn_id").Str
	}
	if id == "" && socket == nil {
		id = c.GetHeader("X-Client-Request-Id")
	}
	if id != "" {
		body, err := common.GetBodyStorage(c)
		if err != nil {
			c.Status(400)
			return nil, true
		}
		raw, err := body.Bytes()
		if err != nil {
			c.Status(400)
			return nil, true
		}
		digest, ok := c.Get("image:original")
		if !ok && r.agent {
			digest = imageRequestDigest(raw)
		} else if !ok {
			digest = sha256.Sum256(raw)
		}
		r.claim = fmt.Sprintf("image:claim:%d:%d:%x:%x:%x", info.UserId, info.TokenId, sha256.Sum256([]byte(c.Request.URL.RequestURI())), sha256.Sum256([]byte(id)), digest)
		ctx := c.Request.Context()
		ok, err = r.store.cache.SetNX(ctx, r.claim, r.owner, time.Hour).Result()
		if err != nil {
			c.Status(503)
			return nil, true
		}
		if !ok {
			r.wait(c, info)
			return nil, true
		}
	}
	// Without a replay store only requests with a stable id need a claim.
	if !r.store.saveOutputs && r.claim == "" {
		return nil, false
	}
	c.Set(recoveryContext, r)
	return r.finish, false
}

var closeClaim = redis.NewScript(`
if redis.call("get",KEYS[1])==ARGV[1] then
 if ARGV[2]=="" then return redis.call("del",KEYS[1]) end
 return redis.call("set",KEYS[1],ARGV[2],"EX",ARGV[3])
end
return 0
`)

func (r *imageRecovery) finish() {
	if r.claim == "" {
		return
	}
	state := ""
	if r.generated {
		state = "unavailable"
		if len(r.images) > 0 && len(r.record.Objects) == len(r.images) {
			state = "ready:" + r.index
		}
	}
	if err := closeClaim.Run(context.Background(), r.store.cache, []string{r.claim}, r.owner, state, int(recoveryTTL.Seconds())).Err(); err != nil {
		common.SysError("image recovery claim finalization failed")
	}
}
func (r *imageRecovery) wait(c *gin.Context, info *relaycommon.RelayInfo) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Minute)
	defer cancel()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		val, err := r.store.cache.Get(ctx, r.claim).Result()
		if err != nil || val == "unavailable" {
			break
		}
		if key, ok := strings.CutPrefix(val, "ready:"); ok {
			if r.replay(c, info, key) {
				return
			}
			break
		}
		select {
		case <-ctx.Done():
			c.Status(504)
			return
		case <-ticker.C:
		}
	}
	c.JSON(http.StatusConflict, gin.H{"error": gin.H{"message": "Image recovery unavailable. Check the original usage log before retrying."}})
}
func CaptureImages(c *gin.Context, raw []byte) {
	r := currentRecovery(c)
	if r == nil {
		return
	}
	data := gjson.GetBytes(raw, "data")
	if !data.Exists() {
		data = gjson.ParseBytes(raw)
	}
	for _, item := range data.Array() {
		if b := item.Get("b64_json").Str; b != "" && len(r.images) < dto.MaxImageN {
			r.generated = true
			if !r.store.saveOutputs {
				return
			}
			r.images = append(r.images, b)
		}
	}
}
func (r *imageRecovery) save() error {
	if !r.store.saveOutputs {
		return errors.New("image recovery disabled")
	}
	ctx := context.Background()
	key := make([]byte, 32)
	rand.Read(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return err
	}
	rec := r.record
	now := time.Now()
	rec.Created = now.Unix()
	rec.Expires = now.Add(recoveryTTL).Unix()
	rec.Secret = key
	for _, image := range r.images {
		if len(image) > base64.StdEncoding.EncodedLen(maxRecoveryBytes) {
			return errors.New("oversized image")
		}
		raw, err := base64.StdEncoding.DecodeString(image)
		if err != nil {
			return err
		}
		switch http.DetectContentType(raw) {
		case "image/png", "image/jpeg", "image/webp":
		default:
			return errors.New("invalid image")
		}
		encrypted := aead.Seal(nil, nil, raw, []byte(r.index))
		name := fmt.Sprintf("%x_%d", rand.Text(), len(encrypted))
		now := time.Now().UTC()
		peaks := "image:peaks:" + now.Format("200601")
		used, err := reserveObject.Run(ctx, r.store.cache, []string{recoveryQueue, "image:bytes", peaks}, rec.Expires, name, len(encrypted), now.Day()).Int64()
		if err != nil {
			return err
		}
		if sum, e := r.store.cache.HGet(ctx, peaks, "sum").Int64(); e == nil && sum >= 8000000000*int64(time.Date(now.Year(), now.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day()) {
			queueTextAlert("🟠 R2 图片本月累计日峰值折算已达免费存储额度的 80%", 24*time.Hour)
		}
		if used >= 8000000000 && used-int64(len(encrypted)) < 8000000000 {
			queueTextAlert("🟠 R2 图片瞬时占用达到 8 GB，请核对账户月用量", 24*time.Hour)
		}
		if _, err = r.store.object("PUT", name, encrypted); err != nil {
			return err
		}
		rec.Objects = append(rec.Objects, name)
	}
	payload, err := common.Marshal(rec)
	if err != nil {
		return err
	}
	ttl := time.Until(time.Unix(rec.Expires, 0))
	if ttl <= 0 {
		return errors.New("expired")
	}
	if err = r.store.cache.Set(ctx, r.index, payload, ttl).Err(); err != nil {
		return err
	}
	r.record = rec
	return nil
}
func (s *recoveryStore) lookup(index string) *imageRecord {
	raw, err := s.cache.Get(context.Background(), index).Bytes()
	var rec imageRecord
	if err != nil || common.Unmarshal(raw, &rec) != nil || rec.Expires <= time.Now().Unix() {
		return nil
	}
	// Entries written before the ten-minute window have no creation field.
	if rec.Created == 0 {
		rec.Created = rec.Expires - int64((30 * time.Minute).Seconds())
	}
	return &rec
}
func (s *recoveryStore) read(rec *imageRecord, index string, i int) []byte {
	if rec == nil || i < 0 || i >= len(rec.Objects) {
		return nil
	}
	block, err := aes.NewCipher(rec.Secret)
	if err != nil {
		return nil
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil
	}
	data, err := s.object("GET", rec.Objects[i], nil)
	if err != nil || rec.Expires <= time.Now().Unix() {
		return nil
	}
	raw, err := aead.Open(nil, nil, data, []byte(index))
	if err != nil {
		return nil
	}
	return raw
}
func DownloadRecoveredImage(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	i, err := strconv.Atoi(c.Query("index"))
	if recovery == nil || err != nil || c.GetInt("id") <= 0 {
		c.Status(404)
		return
	}
	key := recoveryIndex(c.GetInt("id"), c.Param("request"))
	raw := recovery.read(recovery.lookup(key), key, i)
	if len(raw) == 0 {
		c.Status(404)
		return
	}
	mime := http.DetectContentType(raw)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=image-%d.%s", i+1, strings.TrimPrefix(mime, "image/")))
	c.Data(200, mime, raw)
}

// Reconstruct only the public image events. No text, source image or prompt
// is persisted. Replay bypasses the model and both billing stages.
func (r *imageRecovery) replay(c *gin.Context, info *relaycommon.RelayInfo, index string) bool {
	rec := r.store.lookup(index)
	if rec == nil || len(rec.Objects) == 0 {
		return false
	}
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Image-Replayed", "true")
	emit := func(kind string, v gin.H) {
		v["type"] = kind
		if r.socket != nil {
			r.socket(kind, v)
			return
		}
		data, _ := common.Marshal(v)
		fmt.Fprintf(c.Writer, "event: %s\ndata: %s\n\n", kind, data)
		c.Writer.Flush()
	}
	if info.IsStream {
		c.Header("Content-Type", "text/event-stream")
	}
	var images []gin.H
	for i := range rec.Objects {
		b := r.store.read(rec, index, i)
		if len(b) == 0 {
			return c.Writer.Written()
		}
		encoded := base64.StdEncoding.EncodeToString(b)
		if r.agent {
			item := gin.H{"type": "image_generation_call", "id": rec.ItemID, "action": rec.Action, "size": rec.Size, "output_format": strings.TrimPrefix(http.DetectContentType(b), "image/"), "status": "completed", "result": encoded}
			response := gin.H{"id": "resp_" + info.RequestId, "object": "response", "created_at": rec.Created, "model": info.OriginModelName, "status": "completed", "output": []gin.H{item}}
			if !info.IsStream {
				c.JSON(200, response)
				return true
			}
			emit("response.created", gin.H{"sequence_number": 0, "response": gin.H{"id": response["id"], "object": "response", "status": "in_progress", "output": []any{}}})
			emit("response.output_item.added", gin.H{"sequence_number": 1, "output_index": 0, "item": gin.H{"type": "image_generation_call", "id": rec.ItemID, "status": "in_progress"}})
			emit("response.output_item.done", gin.H{"sequence_number": 2, "output_index": 0, "item": item})
			emit("response.completed", gin.H{"sequence_number": 3, "response": response})
			return true
		}
		item := gin.H{"b64_json": encoded}
		if info.IsStream {
			kind := "image_generation.completed"
			if r.edit {
				kind = "image_edit.completed"
			}
			emit(kind, item)
		} else {
			images = append(images, item)
		}
	}
	if info.IsStream {
		fmt.Fprint(c.Writer, "data: [DONE]\n\n")
	} else {
		c.JSON(200, gin.H{"created": rec.Created, "data": images})
	}
	return true
}
