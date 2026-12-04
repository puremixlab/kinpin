package main

import (
	"context"
	"errors"
	"fmt"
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
		t.reconcileStorage(ctx)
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
	node, err := t.storageForSync(ctx, entry)
	var candidate snapshot
	if err == nil {
		candidate, err = t.node.resolve(ctx, entry.Source)
		entry.Observed = candidate.Path
	}
	if err == nil && candidate.ID != entry.ActiveID {
		if node == nil {
			err = t.node.pinAndVerify(ctx, candidate)
		} else {
			err = t.pinWithStorageQuota(ctx, node, entry, candidate)
			if err == nil && entry.quotaAccount() != "" {
				// Quota admission and the new live snapshot were saved in the same transaction.
				return
			}
		}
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
	entry.LastErrorCode = storageErrorCode(err)
	if err != nil {
		entry.LastError = err.Error()
		log.Printf("sync %s: %v", entry.Slug, err)
	}
	if err := t.store.saveSync(entry); err != nil {
		log.Printf("save site %s: %v", entry.Slug, err)
	}
}

type meteredStorageNode interface {
	storageReady() bool
	measureLocalStorage(context.Context, string) (blockManifest, error)
	stageSnapshot(context.Context, snapshot) (*stagedSnapshot, error)
	checkStorageRoom(context.Context, int64) error
	importStagedSnapshot(context.Context, snapshot, *stagedSnapshot, bool) error
	storageRootPinned(context.Context, string) (bool, error)
}

func (t *tracker) storageForSync(ctx context.Context, entry site) (meteredStorageNode, error) {
	node, _ := t.node.(meteredStorageNode)
	if node != nil && !node.storageReady() {
		node = nil
	}
	owner := entry.quotaAccount()
	if owner == "" {
		return node, nil
	}
	activation, err := t.store.activationForAccount(owner)
	if err != nil {
		return nil, err
	}
	if activation.StorageLimitBytes == nil {
		return node, nil
	}
	if node == nil {
		return nil, errStorageUnavailable
	}
	if activation.Storage.AccountingPending {
		missing, err := t.store.storageNeedsMeasurement(owner)
		if err != nil {
			return nil, err
		}
		for _, root := range missing {
			blocks, err := node.measureLocalStorage(ctx, root)
			if err != nil {
				return nil, fmt.Errorf("%w: %v", errStorageAccounting, err)
			}
			if err := t.store.recordMeasuredRoot(owner, root, blocks); err != nil {
				return nil, err
			}
		}
	}
	return node, nil
}

func (t *tracker) pinWithStorageQuota(ctx context.Context, node meteredStorageNode, entry site, candidate snapshot) error {
	archive, err := node.stageSnapshot(ctx, candidate)
	if err != nil {
		return err
	}
	defer archive.close()
	if err := node.checkStorageRoom(ctx, archive.size); err != nil {
		return err
	}
	root := storageRootKey(candidate.CID)
	owner := entry.quotaAccount()
	if owner != "" {
		if err := t.store.reserveSnapshotStorage(entry, owner, root, archive.blocks); err != nil {
			return err
		}
	}
	if err := node.importStagedSnapshot(ctx, candidate, archive, false); err != nil {
		if owner != "" {
			return errors.Join(err, t.store.finishStorageRoot(root, false))
		}
		return err
	}
	if owner != "" {
		candidate.VerifiedAt = time.Now().UTC()
		if err := t.store.recordVerifiedStoragePin(entry, candidate); err != nil {
			return err
		}
	}
	// Only the verified archive can be pinned. The durable intent makes an interrupted pin recoverable.
	if err := node.importStagedSnapshot(ctx, candidate, archive, true); err != nil {
		return err
	}
	if owner != "" {
		return t.store.finishStorageRoot(root, true)
	}
	return nil
}

func (t *tracker) reconcileStorage(ctx context.Context) {
	node, ok := t.node.(meteredStorageNode)
	if !ok {
		return
	}
	roots, err := t.store.pendingStorageRoots()
	if err != nil {
		log.Printf("read storage reservations: %v", err)
		return
	}
	for _, root := range roots {
		var pinned bool
		var err error
		if root.Verified {
			check, cancel := context.WithTimeout(ctx, min(t.timeout, 5*time.Second))
			pinned, err = node.storageRootPinned(check, root.CID)
			cancel()
		}
		if err == nil {
			err = t.store.finishStorageRoot(root.CID, pinned)
		}
		if err != nil {
			log.Printf("recover storage reservation %s: %v", root.CID, err)
		}
	}
}

func storageErrorCode(err error) string {
	switch {
	case errors.Is(err, errStorageQuota):
		return "storage_quota_exceeded"
	case errors.Is(err, errStorageTransfer):
		return "storage_transfer_limit"
	case errors.Is(err, errStorageNodeCapacity):
		return "storage_node_capacity"
	case errors.Is(err, errStorageUnavailable):
		return "storage_quota_unavailable"
	case errors.Is(err, errStorageAccounting):
		return "storage_accounting_pending"
	default:
		return ""
	}
}
