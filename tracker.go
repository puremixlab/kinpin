package main

import (
	"context"
	"log"
	"sync"
	"time"
)

type tracker struct {
	store    *siteStore
	node     siteNode
	interval time.Duration
	timeout  time.Duration
	wake     chan struct{}

	mu      sync.Mutex
	pending map[string]bool
	running string
}

func newTracker(store *siteStore, node siteNode, interval, timeout time.Duration) *tracker {
	return &tracker{
		store: store, node: node, interval: interval, timeout: timeout,
		wake: make(chan struct{}, 1), pending: make(map[string]bool),
	}
}

func (t *tracker) queue(slug string) {
	t.mu.Lock()
	t.pending[slug] = true
	t.mu.Unlock()
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

func (t *tracker) removePending(slug string) {
	t.mu.Lock()
	delete(t.pending, slug)
	t.mu.Unlock()
}

func (t *tracker) syncing(slug string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.running == slug || t.pending[slug]
}

func (t *tracker) run(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		t.scan(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-t.wake:
		}
	}
}

func (t *tracker) scan(ctx context.Context) {
	for _, entry := range t.store.list(nil) {
		if ctx.Err() != nil {
			return
		}
		due := entry.LastChecked == nil || time.Since(*entry.LastChecked) >= t.interval
		t.mu.Lock()
		if t.pending[entry.Slug] {
			delete(t.pending, entry.Slug)
			due = true
		}
		if due {
			t.running = entry.Slug
		}
		t.mu.Unlock()
		if !due {
			continue
		}
		t.check(ctx, entry)
		t.mu.Lock()
		t.running = ""
		t.mu.Unlock()
	}
}

func (t *tracker) check(parent context.Context, entry site) {
	ctx, cancel := context.WithTimeout(parent, t.timeout)
	defer cancel()
	candidate, err := t.node.resolve(ctx, entry.Source)
	entry.Observed = candidate.Path
	if err == nil && candidate.ID != entry.ActiveID {
		err = t.node.pinAndVerify(ctx, candidate)
		if err == nil {
			candidate.VerifiedAt = time.Now().UTC()
			if _, exists := entry.findSnapshot(candidate.ID); !exists {
				entry.Snapshots = append(entry.Snapshots, candidate)
			}
			entry.ActiveID = candidate.ID
		}
	}
	if err == nil {
		entry.ActiveENSTarget = candidate.ensTarget
	}
	if parent.Err() != nil {
		return
	}
	now := time.Now().UTC()
	entry.LastChecked = &now
	entry.LastError = ""
	if err != nil {
		entry.LastError = err.Error()
		log.Printf("sync %s: %v", entry.Slug, err)
	}
	if err := t.store.saveSync(entry); err != nil {
		log.Printf("save site %s: %v", entry.Slug, err)
	}
}
