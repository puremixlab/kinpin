package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/ipfs/go-cid"
)

const storageQuotaSchema = `
	CREATE TABLE IF NOT EXISTS storage_manifests (
		cid TEXT PRIMARY KEY NOT NULL,
		blocks BLOB NOT NULL
	) WITHOUT ROWID;
	CREATE TABLE IF NOT EXISTS account_storage_roots (
		account_id TEXT NOT NULL,
		cid TEXT NOT NULL,
		state INTEGER NOT NULL CHECK (state IN (0, 1, 2)),
		PRIMARY KEY (account_id, cid)
	) WITHOUT ROWID;
	CREATE INDEX IF NOT EXISTS storage_pending_roots ON account_storage_roots(state, cid);
	CREATE TABLE IF NOT EXISTS storage_pin_intents (
		cid TEXT PRIMARY KEY NOT NULL,
		slug TEXT NOT NULL,
		revision TEXT NOT NULL,
		snapshot BLOB NOT NULL,
		ens_target TEXT NOT NULL
	) WITHOUT ROWID;
`

const (
	storageUnmeasured = iota
	storageReserved
	storageRetained
)

var (
	errStorageQuota        = errors.New("account storage limit reached")
	errStorageTransfer     = errors.New("snapshot exceeds the per-sync transfer limit")
	errStorageNodeCapacity = errors.New("storage node capacity reserve reached")
	errStorageUnavailable  = errors.New("bounded storage sync is unavailable")
	errStorageAccounting   = errors.New("existing storage usage could not be measured")
	errStorageSiteChanged  = errors.New("site changed during storage admission")
)

type blockManifest map[string]int64

type storageRoot struct {
	State  int
	Blocks blockManifest
}

type accountStorageUsage struct {
	LimitBytes        *int64 `json:"limitBytes"`
	UsedBytes         int64  `json:"usedBytes"`
	ReservedBytes     int64  `json:"reservedBytes"`
	RemainingBytes    *int64 `json:"remainingBytes"`
	AccountingPending bool   `json:"accountingPending"`
}

func storageRootKey(value string) string {
	root, err := cid.Decode(value)
	if err != nil {
		return value
	}
	return cid.NewCidV1(root.Type(), root.Hash()).String()
}

func (s *siteStore) storageRootsLocked(query func(string, ...any) (*sql.Rows, error), accountID string) (map[string]storageRoot, error) {
	roots := make(map[string]storageRoot)
	if accountID == "" {
		return roots, nil
	}
	rows, err := query(`SELECT r.cid, r.state, m.blocks FROM account_storage_roots r
		LEFT JOIN storage_manifests m ON m.cid = r.cid WHERE r.account_id = ?`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var root string
		var entry storageRoot
		var encoded []byte
		if err := rows.Scan(&root, &entry.State, &encoded); err != nil {
			return nil, err
		}
		if entry.State != storageUnmeasured {
			if err := json.Unmarshal(encoded, &entry.Blocks); err != nil {
				return nil, err
			}
		}
		roots[root] = entry
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, entry := range s.sites {
		if entry.quotaAccount() != accountID {
			continue
		}
		for _, snap := range entry.Snapshots {
			root := storageRootKey(snap.CID)
			if _, ok := roots[root]; !ok {
				roots[root] = storageRoot{State: storageUnmeasured}
			}
		}
	}
	return roots, nil
}

func storageUnion(roots map[string]storageRoot) (used, reserved blockManifest, pending bool) {
	used, reserved = make(blockManifest), make(blockManifest)
	for _, root := range roots {
		switch root.State {
		case storageUnmeasured:
			pending = true
		case storageReserved:
			for key, size := range root.Blocks {
				reserved[key] = size
			}
		case storageRetained:
			for key, size := range root.Blocks {
				used[key] = size
			}
		}
	}
	for block := range used {
		delete(reserved, block)
	}
	return used, reserved, pending
}

func blockBytes(blocks blockManifest) (total int64) {
	for _, size := range blocks {
		total += size
	}
	return total
}

func (s *siteStore) accountStorageLocked(id string, limit *int64) (accountStorageUsage, error) {
	roots, err := s.storageRootsLocked(s.db.Query, id)
	if err != nil {
		return accountStorageUsage{}, err
	}
	used, reserved, pending := storageUnion(roots)
	result := accountStorageUsage{LimitBytes: limit, UsedBytes: blockBytes(used), ReservedBytes: blockBytes(reserved), AccountingPending: pending}
	if limit != nil && !pending {
		remaining := max(*limit-result.UsedBytes-result.ReservedBytes, 0)
		result.RemainingBytes = &remaining
	}
	return result, nil
}

func upsertStorageRoot(exec func(string, ...any) (sql.Result, error), owner, root string, state int) error {
	_, err := exec(`INSERT INTO account_storage_roots (account_id, cid, state) VALUES (?, ?, ?)
		ON CONFLICT(account_id, cid) DO UPDATE SET state = MAX(account_storage_roots.state, excluded.state)`, owner, root, state)
	return err
}

func writeStorageManifest(tx *sql.Tx, owner, root string, blocks blockManifest, state int) error {
	encoded, err := json.Marshal(blocks)
	if err != nil {
		return err
	}
	if _, err := tx.Exec("INSERT INTO storage_manifests (cid, blocks) VALUES (?, ?) ON CONFLICT(cid) DO NOTHING", root, encoded); err != nil {
		return err
	}
	return upsertStorageRoot(tx.Exec, owner, root, state)
}

func (s *siteStore) storageNeedsMeasurement(accountID string) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	roots, err := s.storageRootsLocked(s.db.Query, accountID)
	if err != nil {
		return nil, err
	}
	var missing []string
	for root, record := range roots {
		if record.State == storageUnmeasured {
			missing = append(missing, root)
		}
	}
	slices.Sort(missing)
	return missing, nil
}

func (s *siteStore) recordMeasuredRoot(owner, root string, blocks blockManifest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	exists, err := accountExists(tx.QueryRow, owner)
	if err != nil {
		return err
	}
	if !exists {
		return errStorageSiteChanged
	}
	if err := writeStorageManifest(tx, owner, root, blocks, storageRetained); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *siteStore) reserveSnapshotStorage(entry site, owner, root string, blocks blockManifest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, exists := s.sites[entry.Slug]
	if !exists || current.SourceRevision != entry.SourceRevision || current.quotaAccount() != owner {
		return errStorageSiteChanged
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var pinInProgress bool
	if err := tx.QueryRow("SELECT EXISTS (SELECT 1 FROM storage_pin_intents WHERE cid = ?)", root).Scan(&pinInProgress); err != nil {
		return err
	}
	if pinInProgress {
		return errStorageAccounting
	}
	activation, err := s.activationForAccountLocked(tx.QueryRow, owner)
	if err != nil {
		return err
	}
	if limit := activation.StorageLimitBytes; limit != nil {
		roots, err := s.storageRootsLocked(tx.Query, owner)
		if err != nil {
			return err
		}
		used, reserved, pending := storageUnion(roots)
		if pending {
			return errStorageAccounting
		}
		var added int64
		for key, size := range blocks {
			_, alreadyUsed := used[key]
			_, alreadyReserved := reserved[key]
			if !alreadyUsed && !alreadyReserved {
				added += size
			}
		}
		if added > max(*limit-blockBytes(used)-blockBytes(reserved), 0) {
			return errStorageQuota
		}
	}
	if err := writeStorageManifest(tx, owner, root, blocks, storageReserved); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *siteStore) recordVerifiedStoragePin(entry site, version snapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, exists := s.sites[entry.Slug]
	if !exists || current.SourceRevision != entry.SourceRevision || current.quotaAccount() != entry.quotaAccount() {
		return errStorageSiteChanged
	}
	body, err := json.Marshal(version)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO storage_pin_intents (cid, slug, revision, snapshot, ens_target) VALUES (?, ?, ?, ?, ?)`,
		storageRootKey(version.CID), entry.Slug, entry.SourceRevision, body, version.ensTarget)
	return err
}

type pendingStorageRoot struct {
	CID      string
	Verified bool
}

func (s *siteStore) pendingStorageRoots() ([]pendingStorageRoot, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT pending.cid, EXISTS (SELECT 1 FROM storage_pin_intents i WHERE i.cid = pending.cid)
		FROM (SELECT cid FROM account_storage_roots WHERE state = ? UNION SELECT cid FROM storage_pin_intents) pending
		ORDER BY pending.cid`, storageReserved)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var roots []pendingStorageRoot
	for rows.Next() {
		var root pendingStorageRoot
		if err := rows.Scan(&root.CID, &root.Verified); err != nil {
			return nil, err
		}
		roots = append(roots, root)
	}
	return roots, rows.Err()
}

func (s *siteStore) finishStorageRoot(root string, pinned bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var saved *site
	var slug, revision, ensTarget string
	var body []byte
	err = tx.QueryRow("SELECT slug, revision, snapshot, ens_target FROM storage_pin_intents WHERE cid = ?", root).
		Scan(&slug, &revision, &body, &ensTarget)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if pinned && err == nil {
		if _, err := tx.Exec("UPDATE account_storage_roots SET state = ? WHERE cid = ? AND state = ?", storageRetained, root, storageReserved); err != nil {
			return err
		}
		if existing, ok := s.sites[slug]; ok && existing.SourceRevision == revision {
			var version snapshot
			if err := json.Unmarshal(body, &version); err != nil {
				return err
			}
			current := copySite(existing)
			if _, exists := current.findSnapshot(version.ID); !exists {
				current.Snapshots = append(current.Snapshots, version)
			}
			current.ActiveID, current.ActiveENSTarget = version.ID, ensTarget
			current.Observed, current.LastChecked = version.Path, &version.VerifiedAt
			current.LastError, current.LastErrorCode = "", ""
			if err := saveSQLiteSite(tx.Exec, current); err != nil {
				return err
			}
			saved = &current
		}
	} else {
		if _, err := tx.Exec("DELETE FROM account_storage_roots WHERE cid = ? AND state = ?", root, storageReserved); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM storage_manifests WHERE cid = ?
			AND NOT EXISTS (SELECT 1 FROM account_storage_roots WHERE cid = ?)`, root, root); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("DELETE FROM storage_pin_intents WHERE cid = ?", root); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if saved != nil {
		s.sites[slug] = *saved
	}
	return nil
}

func mergeStorageRoots(tx *sql.Tx, owner, previous string) error {
	if _, err := tx.Exec(`INSERT INTO account_storage_roots (account_id, cid, state)
		SELECT ?, cid, state FROM account_storage_roots WHERE account_id = ?
		ON CONFLICT(account_id, cid) DO UPDATE SET state = MAX(account_storage_roots.state, excluded.state)`, owner, previous); err != nil {
		return err
	}
	_, err := tx.Exec("DELETE FROM account_storage_roots WHERE account_id = ?", previous)
	return err
}

type snapshotStorageUsage struct {
	ID    string `json:"id"`
	CID   string `json:"cid"`
	Bytes *int64 `json:"bytes"`
}

type siteStorageUsage struct {
	UsedBytes         int64                  `json:"usedBytes"`
	AccountingPending bool                   `json:"accountingPending"`
	Snapshots         []snapshotStorageUsage `json:"snapshots"`
}

func (s *siteStore) siteStorage(entry site) (siteStorageUsage, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	roots, err := s.storageRootsLocked(s.db.Query, entry.quotaAccount())
	if err != nil {
		return siteStorageUsage{}, err
	}
	result := siteStorageUsage{Snapshots: make([]snapshotStorageUsage, 0, len(entry.Snapshots))}
	unique := make(blockManifest)
	for _, version := range entry.Snapshots {
		item := snapshotStorageUsage{ID: version.ID, CID: version.CID}
		root := roots[storageRootKey(version.CID)]
		if root.State == storageRetained {
			size := blockBytes(root.Blocks)
			item.Bytes = &size
			for key, length := range root.Blocks {
				unique[key] = length
			}
		} else {
			result.AccountingPending = true
		}
		result.Snapshots = append(result.Snapshots, item)
	}
	result.UsedBytes = blockBytes(unique)
	return result, nil
}
