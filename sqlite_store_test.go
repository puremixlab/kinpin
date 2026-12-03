package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func openTestSiteStore(t *testing.T, dbFile string) *siteStore {
	t.Helper()
	store, err := openStore(dbFile, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestSiteDatabaseImportsJSONOnlyOnceAndExportsCurrentState(t *testing.T) {
	dir := t.TempDir()
	legacyFile := filepath.Join(dir, "sites.json")
	dbFile := filepath.Join(dir, "站点 #1%.sqlite")
	now := time.Date(2026, 12, 3, 8, 15, 0, 0, time.UTC)
	legacy := map[string]site{
		"example": {
			Slug: "example", Source: "example.eth", Wallet: "fixture-wallet", TokenHash: "fixture-token-hash",
			ActivationID: "fixture-activation-id", SocialAccounts: map[string]string{"github": "fixture-social-hash"},
			GatewayEnabled: true, ActiveID: "snapshot-1", ActiveENSTarget: "fixture-ens", LastChecked: &now,
			Observed: "last-observation", LastError: "last-error",
			Snapshots:       []snapshot{{ID: "snapshot-1", CID: "fixture-cid", Path: "/ipfs/fixture-cid", VerifiedAt: now}},
			CommentsEnabled: true,
			Comments: []comment{
				{ID: "first", ArticleID: "article", Name: "测试读者", Body: "一", Status: commentApproved, CreatedAt: now},
				{ID: "second", ArticleID: "article", Body: "二", Status: commentPending, CreatedAt: now.Add(time.Second)},
			},
			Telegram: telegramSite{
				Binding: &telegramBinding{ID: "channel-binding", ChatID: -100, Title: "测试频道", ReviewerIDs: []int64{10}, AllowPublic: true},
				Pairing: &telegramPairing{Code: "replacement-pair", ExpiresAt: now.Add(time.Minute), TargetChatID: -101},
				Deliveries: map[string]telegramDelivery{
					"first":  {MessageID: 4, Rendered: commentApproved},
					"second": {MessageID: 5, RetryAt: now.Add(time.Second), Attempts: 2},
				},
			},
		},
		"admin": {
			Slug: "admin", Source: "other.eth", Wallet: "other-wallet", TokenHash: "other-token-hash",
			ActivationID: "other-activation-id", Snapshots: []snapshot{},
		},
	}
	raw, err := json.MarshalIndent(legacy, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyFile, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := openStore(dbFile, legacyFile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for slug, expected := range legacy {
		if got, ok := store.get(slug); !ok || !reflect.DeepEqual(got, expected) {
			t.Fatalf("imported site %q differs from legacy data: %+v", slug, got)
		}
	}
	job, _ := store.nextTelegramJob(now.Add(time.Minute), nil)
	if job.comment.ID != "second" || job.delivery.MessageID != 5 || !job.allowPublic {
		t.Fatalf("imported Telegram retry was not scheduled: %+v", job)
	}
	if result, err := store.reviewTelegramComment(telegramScope{}, -100, 5, 10, commentHidden); err != nil || result != commentHidden {
		t.Fatalf("imported Telegram message could not be reviewed: %q %v", result, err)
	}
	if _, _, err := store.add("new", "new.eth"); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(legacyFile); err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("legacy JSON changed during import or SQLite writes: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyFile, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	reopened, err := openStore(dbFile, legacyFile)
	if err != nil {
		t.Fatalf("reopening a migrated database reread stale legacy JSON: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	got, _ := reopened.get("example")
	if got.Comments[1].Status != commentHidden || got.Telegram.Deliveries["second"].MessageID != 5 {
		t.Fatalf("the SQLite review or delivery was lost: %+v", got)
	}
	if _, ok := reopened.get("new"); !ok {
		t.Fatal("site added after the import is missing")
	}
	old := legacy["admin"]
	if entry, created, err := reopened.add(old.Slug, old.Source); err != nil || created || !reflect.DeepEqual(entry, old) {
		t.Fatalf("administrator replay for an existing system slug failed: created=%v, err=%v", created, err)
	}
	if entry, created, err := reopened.redeem(old.Slug, old.Source, siteAccess{wallet: old.Wallet},
		old.ActivationID, storedSiteToken{hash: old.TokenHash}); err != nil || created || !reflect.DeepEqual(entry, old) {
		t.Fatalf("activation replay for an existing system slug failed: created=%v, err=%v", created, err)
	}

	exportFile := filepath.Join(dir, "rollback.json")
	if err := exportSites(dbFile, exportFile); err != nil {
		t.Fatal(err)
	}
	exported, err := readLegacySites(exportFile)
	if err != nil || len(exported) != 3 || !reflect.DeepEqual(exported["example"], got) {
		t.Fatalf("rollback JSON does not contain current SQLite data: %+v, %v", exported, err)
	}
	if err := exportSites(dbFile, exportFile); !errors.Is(err, os.ErrExist) {
		t.Fatalf("export overwrote or did not protect an existing file: %v", err)
	}
}

func TestSiteDatabaseRetriesAfterInvalidLegacyInput(t *testing.T) {
	dir := t.TempDir()
	legacyFile := filepath.Join(dir, "sites.json")
	dbFile := filepath.Join(dir, "sites.sqlite")
	if err := os.WriteFile(legacyFile, []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}
	if store, err := openStore(dbFile, legacyFile); err == nil {
		_ = store.Close()
		t.Fatal("invalid legacy file initialized the database")
	}
	if err := os.WriteFile(legacyFile, []byte(`{"recovered":{"slug":"recovered","source":"example.eth","snapshots":[]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := openStore(dbFile, legacyFile)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, ok := store.get("recovered"); !ok {
		t.Fatal("corrected legacy input was not imported")
	}
}

func TestSQLiteWriteFailureKeepsCommentAndDeliveryTogether(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sites.sqlite")
	store := openTestSiteStore(t, file)
	now := time.Date(2026, 12, 3, 8, 15, 0, 0, time.UTC)
	entry := site{Slug: "example", Source: "example.eth", CommentsEnabled: true, Telegram: telegramSite{
		Binding: &telegramBinding{ID: "binding", ChatID: -100},
	}}
	if err := store.saveLocked(entry); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`CREATE TRIGGER reject_site_update BEFORE UPDATE ON sites
		BEGIN SELECT RAISE(ABORT, 'fixture write failed'); END`); err != nil {
		t.Fatal(err)
	}
	incoming := comment{ID: "comment", ArticleID: "article", Body: "留言", Status: commentPending, CreatedAt: now}
	if _, err := store.addComment(entry.Slug, incoming, true); err == nil {
		t.Fatal("the test write did not fail")
	}
	saved, _ := store.get(entry.Slug)
	if len(saved.Comments) != 0 || len(saved.Telegram.Deliveries) != 0 {
		t.Fatalf("failed write published partial state in memory: %+v", saved)
	}
	if _, err := store.db.Exec("DROP TRIGGER reject_site_update"); err != nil {
		t.Fatal(err)
	}
	if queued, err := store.addComment(entry.Slug, incoming, true); err != nil || !queued {
		t.Fatalf("retry did not save the comment and its delivery: queued=%v err=%v", queued, err)
	}
	reopened := openTestSiteStore(t, file)
	saved, _ = reopened.get(entry.Slug)
	if len(saved.Comments) != 1 || len(saved.Telegram.Deliveries) != 1 {
		t.Fatalf("SQLite did not persist both parts of the retried write: %+v", saved)
	}
}
