package controller

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type discovery struct {
	Name, External, Model, Protocols string
}

func catalogGroupID(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case float64:
		if v > 0 && v < 1<<53 && v == float64(int64(v)) {
			return fmt.Sprint(int64(v))
		}
	}
	return ""
}

func candidateCatalog(raw []byte) []discovery {
	var envelope struct{ Data any }
	if common.Unmarshal(raw, &envelope) != nil {
		return nil
	}
	root, _ := envelope.Data.(map[string]any)
	var out []discovery
	groups, _ := root["groups"].([]any)
	for _, entry := range groups {
		g, _ := entry.(map[string]any)
		name, _ := g["name"].(string)
		id := catalogGroupID(g["id"])
		items, _ := g["models"].([]any)
		for _, v := range items {
			m, _ := v.(map[string]any)
			key, _ := m["name"].(string)
			out = append(out, discovery{name, id, key, ""})
		}
	}
	list, _ := root["list"].([]any)
	if entries, ok := envelope.Data.([]any); ok {
		list = entries
	}
	for _, entry := range list {
		m, _ := entry.(map[string]any)
		key, _ := m["canonicalName"].(string)
		tags, _ := m["channelTags"].([]any)
		if key == "" {
			key, _ = m["model_name"].(string)
			tags, _ = m["enable_groups"].([]any)
		}
		paths, _ := m["protocols"].([]any)
		var protocols []string
		for _, p := range paths {
			info, _ := p.(map[string]any)
			path, _ := info["path"].(string)
			if path != "" {
				protocols = append(protocols, path)
			}
		}
		slices.Sort(protocols)
		for _, v := range tags {
			name, _ := v.(string)
			out = append(out, discovery{name, "", key, strings.Join(slices.Compact(protocols), ",")})
		}
	}
	return out
}

func registerCandidates(ctx context.Context, origin string, items []discovery, source string) (int, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || len(origin) > 191 {
		return 0, gorm.ErrInvalidData
	}
	now := time.Now().UnixMilli()
	var result int
	err = model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var groups []model.UpstreamCandidate
		if err := tx.Where("origin = ?", origin).Find(&groups).Error; err != nil {
			return err
		}
		byKey := map[string]model.UpstreamCandidate{}
		ids := []int{}
		for _, g := range groups {
			byKey[g.Identity] = g
			ids = append(ids, g.ID)
		}
		var entries []model.CandidateModel
		if len(ids) > 0 {
			if err := tx.Where("candidate_id IN ?", ids).Find(&entries).Error; err != nil {
				return err
			}
		}
		type pair struct {
			id   int
			name string
		}
		targets := map[pair]model.CandidateModel{}
		for _, t := range entries {
			targets[pair{t.CandidateID, t.Model}] = t
		}
		var additions []model.CandidateModel
		var seen []int
		for _, v := range items {
			if !upstreamID.MatchString(v.Model) || strings.TrimSpace(v.Name) == "" || len(v.Name) > 240 || len(v.External) > 191 || len(v.Protocols) > 2048 {
				continue
			}
			identity := "name:" + v.Name
			if v.External != "" {
				identity = "id:" + v.External
			}
			g, ok := byKey[identity]
			if !ok {
				g = model.UpstreamCandidate{Origin: origin, Identity: identity, Name: v.Name, LastSeen: now, Source: source}
				if err := tx.Create(&g).Error; err != nil {
					return err
				}
			} else if g.LastSeen != now && source == "catalog" {
				updates := map[string]any{"last_seen": now}
				if g.Name != v.Name {
					updates["aliases"] = strings.TrimSpace(g.Aliases + "\n" + g.Name)
					updates["name"] = v.Name
					updates["changed_at"] = now
				}
				if err := tx.Model(&g).Updates(updates).Error; err != nil {
					return err
				}
				g.LastSeen = now
			}
			byKey[identity] = g
			result = g.ID
			k := pair{g.ID, v.Model}
			t, exists := targets[k]
			if !exists {
				t = model.CandidateModel{CandidateID: g.ID, Model: v.Model, Protocols: v.Protocols, LastSeen: now, Manual: source == "manual"}
				additions = append(additions, t)
			} else if source == "catalog" && t.ID > 0 {
				seen = append(seen, t.ID)
				if t.Protocols != v.Protocols {
					if err := tx.Model(&t).Updates(map[string]any{"protocols": v.Protocols, "changed_at": now}).Error; err != nil {
						return err
					}
				}
			}
			targets[k] = t
		}
		if len(seen) > 0 {
			if err := tx.Model(&model.CandidateModel{}).Where("id IN ?", seen).Update("last_seen", now).Error; err != nil {
				return err
			}
		}
		if len(additions) > 0 {
			return tx.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(additions, 200).Error
		}
		return nil
	})
	return result, err
}
