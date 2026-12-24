package controller

import (
	"context"
	"slices"
	"time"
)

// Keep the operator's selection separate from the supplier's mutable display
// name. The snapshot is shared by all nodes, unlike local procurement.json.
type procurementBinding struct {
	Channel, Configured, ID, Name string
}

func (r procurementRule) boundTo(delta upstreamChanges) procurementRule {
	b := delta.Binding
	if b != nil && delta.QuoteOrigin == r.Origin && b.Channel == r.Name && b.Configured == r.Group && (r.GroupID == "" || r.GroupID == b.ID) {
		r.GroupID = b.ID
		r.Group = b.Name
	}
	return r
}

// Only bootstrap an old name-only rule if the whole catalog agrees on the ID.
// Once pinned, a missing ID must never fall back to the old name.
func (r procurementRule) binding(last upstreamChanges, previous, current publicBook) *procurementBinding {
	if r.Origin == "" {
		return nil
	}
	effective := r.boundTo(last)
	id := effective.GroupID
	if id == "" && r.Group != "" {
		if last.Binding == nil && last.QuoteOrigin == r.Origin {
			for _, pending := range last.PendingQuotes {
				if pending == "" {
					continue
				}
				if id != "" && id != pending {
					return nil
				}
				id = pending
			}
		}
		for _, book := range []publicBook{previous, current} {
			if id != "" {
				break
			}
			for _, quotes := range book {
				for _, q := range quotes {
					if q.Group != r.Group {
						continue
					}
					if q.GroupID == "" || (id != "" && id != q.GroupID) {
						return nil
					}
					id = q.GroupID
				}
			}
		}
	}
	if id == "" {
		return nil
	}
	b := &procurementBinding{Channel: r.Name, Configured: r.Group, ID: id, Name: effective.Group}
	name := ""
	for _, quotes := range current {
		for _, q := range quotes {
			if q.GroupID != id {
				continue
			}
			if q.Group == "" || (name != "" && name != q.Group) || quoteByGroupID(quotes, id) == nil {
				return b
			}
			name = q.Group
		}
	}
	if name != "" {
		b.Name = name
	}
	return b
}

type quoteCheck struct {
	group, groupID, model, kumoTag string
}

func (r procurementRule) quoteCheck(model string) quoteCheck {
	c := quoteCheck{group: r.Group, groupID: r.GroupID, model: model}
	k := r.KumoCatalog
	if r.Origin == "https://kumoapi.com" && r.GroupID == "" && r.Group != "" && k != nil && k.Group == r.Group && slices.Contains(k.Models, model) {
		c.kumoTag = k.Tag
	}
	return c
}

func (c quoteCheck) quote(quotes []publicQuote) *publicQuote {
	if c.groupID != "" {
		return quoteByGroupID(quotes, c.groupID)
	}
	if c.kumoTag != "" {
		if len(quotes) != 1 {
			return nil
		}
		q := &quotes[0]
		if q.Group != "" || q.GroupID != "" || q.KumoTag != c.kumoTag || q.Rates["p"] <= 0 || q.Rates["c"] <= 0 {
			return nil
		}
		return q
	}
	var match *publicQuote
	for i := range quotes {
		q := &quotes[i]
		if q.Group != c.group {
			continue
		}
		if match != nil {
			return nil
		}
		match = q
	}
	return match
}

func (c quoteCheck) missing(book publicBook) bool {
	q := c.quote(book[c.model])
	return q == nil || q.Multiplier <= 0
}

// A batch is shared by every channel using the same pricing endpoint.
type quoteBatch struct {
	targets  map[quoteCheck]int
	failures int
}

func (b *quoteBatch) observe(book publicBook) bool {
	if len(book) == 0 {
		b.failures++
		return true
	}
	missing := false
	for c := range b.targets {
		if c.missing(book) {
			missing = true
			b.targets[c]++
		}
	}
	return missing
}

// Only the affected channel stays stale if another group vanishes on a
// retry or a failed HTTP read interrupts confirmation.
func (b *quoteBatch) inconclusive(book publicBook, targets []quoteCheck) bool {
	if len(book) == 0 {
		return b.failures != 3
	}
	for _, c := range targets {
		if c.missing(book) && b.targets[c] != 3 {
			return true
		}
	}
	return false
}

func readQuoteBook(ctx context.Context, url string) publicBook {
	if url == upstreamCatalogs[yunquOrigin] {
		return yunquPurchaseBook(ctx)
	}
	return parsePublicBook(catalogRead(ctx, url, nil))
}

// Share one retry per endpoint per round. Never reissue a model request,
// a wallet check, or an authenticated model listing.
func recheckQuotes(ctx context.Context, books map[string]publicBook, batches map[string]*quoteBatch, delays [2]time.Duration) error {
	var retry []string
	for url, b := range batches {
		if b.observe(books[url]) {
			retry = append(retry, url)
		}
	}
	for _, delay := range delays {
		if len(retry) == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		again := retry[:0]
		for _, url := range retry {
			books[url] = readQuoteBook(ctx, url)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if batches[url].observe(books[url]) {
				again = append(again, url)
			}
		}
		retry = again
	}
	return nil
}
