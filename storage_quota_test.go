package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func createQuotaTestSite(t *testing.T, store *siteStore, limit int64) (string, site) {
	t.Helper()
	wallet := loginIdentity{walletProvider, "0x0000000000000000000000000000000000004321"}
	if err := store.ensureAccount(wallet); err != nil {
		t.Fatal(err)
	}
	owner := store.accountID(wallet)
	policy := activationPolicy{SelfServiceEnabled: true, LegacyCodeIssuanceEnabled: true, DefaultSiteLimit: 2}
	if err := store.setActivationPolicy(policy); err != nil {
		t.Fatal(err)
	}
	if _, err := store.activationAccount(owner, &activationOverride{Eligible: true, StorageLimitBytes: &limit}); err != nil {
		t.Fatal(err)
	}
	entry, _, err := store.registerSelfService("managed", "example.eth", wallet, storedSiteToken{"quota-test", "saved"})
	if err != nil {
		t.Fatal(err)
	}
	return owner, entry
}

func TestStorageLedgerSharesBlocksAndSurvivesSiteDeletion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sites.sqlite")
	store := openTestSiteStore(t, path)
	owner, entry := createQuotaTestSite(t, store, 13)
	check := func(active, reserved int64) {
		t.Helper()
		view, err := store.activationForAccount(owner)
		if err != nil || view.Storage.UsedBytes != active || view.Storage.ReservedBytes != reserved {
			t.Fatalf("unexpected capacity: %+v, %v", view.Storage, err)
		}
	}
	reserve := func(root string, blocks blockManifest) error {
		return store.reserveSnapshotStorage(entry, owner, root, blocks)
	}
	if err := reserve("one", blockManifest{"a": 8, "b": 2}); err != nil {
		t.Fatal(err)
	}
	check(0, 10)
	if err := reserve("over", blockManifest{"b": 2, "c": 4}); !errors.Is(err, errStorageQuota) {
		t.Fatalf("expected the pending reservation to count toward the limit: %v", err)
	}
	validated := snapshot{ID: "first", CID: "one", Path: "/ipfs/one", VerifiedAt: time.Now().UTC()}
	if err := store.recordVerifiedStoragePin(entry, validated); err != nil {
		t.Fatal(err)
	}
	if err := store.finishStorageRoot("one", true); err != nil {
		t.Fatal(err)
	}
	if err := reserve("two", blockManifest{"a": 8, "c": 3}); err != nil {
		t.Fatal(err)
	}
	check(10, 3)
	reopened := openTestSiteStore(t, path)
	pending, err := reopened.pendingStorageRoots()
	if err != nil || len(pending) != 1 || pending[0].CID != "two" || pending[0].Verified {
		t.Fatalf("lost the pending import across reopen: %v %v", pending, err)
	}
	if err := reopened.finishStorageRoot("two", false); err != nil {
		t.Fatal(err)
	}
	view, err := reopened.activationForAccount(owner)
	if err != nil || view.Storage.ReservedBytes != 0 || view.Storage.UsedBytes != 10 {
		t.Fatalf("the pending quota was not released: %+v %v", view.Storage, err)
	}

	if err := reopened.deleteSite(entry.Slug); err != nil {
		t.Fatal(err)
	}
	view, err = reopened.activationForAccount(owner)
	if err != nil || view.UsedSites != 0 || view.Storage.UsedBytes != 10 {
		t.Fatalf("deletion should release the site slot and retain its pin charge: %+v %v", view, err)
	}
}

func TestStorageQuotaNeedsStagingBeforeSync(t *testing.T) {
	store := openTestSiteStore(t, filepath.Join(t.TempDir(), "sites.sqlite"))
	_, entry := createQuotaTestSite(t, store, 1024)
	tracker := newTracker(store, &testNode{}, time.Minute, time.Second)
	tracker.check(context.Background(), entry)
	updated, ok := store.get(entry.Slug)
	if !ok || updated.LastErrorCode != "storage_quota_unavailable" || len(updated.Snapshots) != 0 {
		t.Fatalf("a metered account should wait for bounded staging: %+v", updated)
	}
}

type fixtureStorageNode struct {
	*kuboNode
	next snapshot
}

func (node *fixtureStorageNode) resolve(context.Context, string) (snapshot, error) {
	return node.next, nil
}

// Fixture setup starts two offline Kubo processes and loads the roots into staging only.
func TestStorageQuotaWithKubo(t *testing.T) {
	stageURL, mainURL, gateway := os.Getenv("KINPIN_TEST_STAGE_RPC"), os.Getenv("KINPIN_TEST_PRIMARY_RPC"), os.Getenv("KINPIN_TEST_GATEWAY")
	if stageURL == "" || mainURL == "" || gateway == "" {
		t.Skip("requires two isolated Kubo test nodes")
	}
	stage, err := url.Parse(stageURL)
	if err != nil {
		t.Fatal(err)
	}
	primary, err := url.Parse(mainURL)
	if err != nil {
		t.Fatal(err)
	}
	gw, err := url.Parse(gateway)
	if err != nil {
		t.Fatal(err)
	}
	rootA := os.Getenv("KINPIN_TEST_ROOT_A")
	rootB := os.Getenv("KINPIN_TEST_ROOT_B")
	rootC := os.Getenv("KINPIN_TEST_ROOT_C")
	makeSnapshot := func(root string) snapshot {
		t.Helper()
		result, err := snapshotFromPath("/ipfs/" + root)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	node := &fixtureStorageNode{kuboNode: &kuboNode{
		rpcURL: primary, gatewayURL: gw, gatewayHost: gw.Host,
		client:  &http.Client{Timeout: 8 * time.Second},
		storage: storageSyncConfig{stageRPC: stage, transferBytes: 1 << 20, repoBytes: 500 << 20, scratchDir: t.TempDir()},
	}}
	ctx := context.Background()
	missingPin := func(root string) {
		t.Helper()
		pinned, err := node.storageRootPinned(ctx, storageRootKey(root))
		if err != nil || pinned {
			t.Fatalf("%s unexpectedly fixed: pinned=%t %v", root, pinned, err)
		}
	}
	missingPin(rootA)
	missingPin(rootB)
	data := openTestSiteStore(t, filepath.Join(t.TempDir(), "sites.sqlite"))
	owner, entry := createQuotaTestSite(t, data, 0)
	tracker := newTracker(data, node, time.Minute, 20*time.Second)
	check := func(root, expected string) {
		t.Helper()
		node.next = makeSnapshot(root)
		entry, _ = data.get(entry.Slug)
		tracker.check(ctx, entry)
		entry, _ = data.get(entry.Slug)
		if entry.LastErrorCode != expected || (expected == "" && entry.LastError != "") {
			t.Fatalf("sync error for %s: %q (%s), expected %q", root, entry.LastErrorCode, entry.LastError, expected)
		}
	}
	check(rootA, "storage_quota_exceeded")
	missingPin(rootA)
	limit := int64(1 << 20)
	if _, err := data.activationAccount(owner, &activationOverride{Eligible: true, StorageLimitBytes: &limit}); err != nil {
		t.Fatal(err)
	}
	check(rootA, "")
	if entry.ActiveID != makeSnapshot(rootA).ID {
		t.Fatal("first verified snapshot did not go live")
	}
	blocksA, err := node.measureLocalStorage(ctx, storageRootKey(rootA))
	if err != nil {
		t.Fatal(err)
	}
	used := blockBytes(blocksA)
	if _, err := data.activationAccount(owner, &activationOverride{Eligible: true, StorageLimitBytes: &used}); err != nil {
		t.Fatal(err)
	}
	check(rootB, "storage_quota_exceeded")
	missingPin(rootB)
	if entry.ActiveID != makeSnapshot(rootA).ID {
		t.Fatal("an over-quota candidate replaced an existing verified version")
	}
	if _, err := data.activationAccount(owner, &activationOverride{Eligible: true, StorageLimitBytes: &limit}); err != nil {
		t.Fatal(err)
	}
	check(rootB, "")
	blocksB, err := node.measureLocalStorage(ctx, storageRootKey(rootB))
	if err != nil {
		t.Fatal(err)
	}
	report, err := data.activationForAccount(owner)
	usedBoth := report.Storage.UsedBytes
	if err != nil || usedBoth <= used || usedBoth >= used+blockBytes(blocksB) || report.Storage.ReservedBytes != 0 {
		t.Fatalf("shared blocks were not accounted once: %+v %v", report.Storage, err)
	}
	siteView, err := data.siteStorage(entry)
	if err != nil || siteView.UsedBytes != usedBoth || len(siteView.Snapshots) != 2 {
		t.Fatalf("unexpected per-site storage response: %+v %v", siteView, err)
	}
	otherGateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("non-HTML fixture"))
	}))
	defer otherGateway.Close()
	badGateway, _ := url.Parse(otherGateway.URL)
	node.gatewayURL = badGateway
	node.next = makeSnapshot(rootC)
	tracker.check(ctx, entry)
	entry, _ = data.get(entry.Slug)
	if entry.ActiveID != makeSnapshot(rootB).ID || entry.LastError == "" {
		t.Fatalf("an index that failed gateway validation changed the live snapshot: %+v", entry)
	}
	missingPin(rootC)
	tracker.reconcileStorage(ctx)
	afterInvalid, err := data.activationForAccount(owner)
	if err != nil || afterInvalid.Storage.UsedBytes != usedBoth || afterInvalid.Storage.ReservedBytes != 0 {
		t.Fatalf("gateway verification failure changed usage: %+v %v", afterInvalid.Storage, err)
	}
	node.gatewayURL = gw
	node.storage.transferBytes = 1
	check(rootC, "storage_transfer_limit")
	missingPin(rootC)
	node.storage.transferBytes = 1 << 20
	node.storage.repoBytes = 1
	check(rootC, "storage_node_capacity")
	missingPin(rootC)
	if entry.ActiveID != makeSnapshot(rootB).ID {
		t.Fatal("global disk admission replaced the active version")
	}

	unowned, _, err := data.add("unowned", "example.eth")
	if err != nil {
		t.Fatal(err)
	}
	tracker.check(ctx, unowned)
	unowned, _ = data.get("unowned")
	if unowned.LastErrorCode != "storage_node_capacity" || unowned.ActiveID != "" {
		t.Fatalf("a site without an owner bypassed node capacity: %+v", unowned)
	}
	missingPin(rootC)

	another := loginIdentity{walletProvider, "0x0000000000000000000000000000000000004322"}
	if err := data.ensureAccount(another); err != nil {
		t.Fatal(err)
	}
	otherID := data.accountID(another)
	if _, _, err := data.add("recovery", "example.eth"); err != nil {
		t.Fatal(err)
	}
	if err := data.assignQuotaAccount("recovery", otherID); err != nil {
		t.Fatal(err)
	}
	otherSite, _ := data.get("recovery")
	if err := data.reserveSnapshotStorage(otherSite, otherID, storageRootKey(rootA), blocksA); err != nil {
		t.Fatal(err)
	}
	tracker.reconcileStorage(ctx)
	unverified, err := data.activationForAccount(otherID)
	if err != nil || unverified.Storage.UsedBytes != 0 || unverified.Storage.ReservedBytes != 0 {
		t.Fatalf("a pin belonging to another account billed an unverified reservation: %+v %v", unverified.Storage, err)
	}
	if err := data.reserveSnapshotStorage(otherSite, otherID, storageRootKey(rootA), blocksA); err != nil {
		t.Fatal(err)
	}
	recovering := makeSnapshot(rootA)
	recovering.VerifiedAt = time.Now().UTC()
	if err := data.recordVerifiedStoragePin(otherSite, recovering); err != nil {
		t.Fatal(err)
	}
	tracker.reconcileStorage(ctx)
	afterRecovery, err := data.activationForAccount(otherID)
	recoveredSite, _ := data.get(otherSite.Slug)
	if err != nil || afterRecovery.Storage.UsedBytes != used || afterRecovery.Storage.ReservedBytes != 0 ||
		recoveredSite.ActiveID != recovering.ID || len(recoveredSite.Snapshots) != 1 {
		t.Fatalf("could not recover a verified pin and its snapshot: %+v %+v %v", afterRecovery.Storage, recoveredSite, err)
	}
}
