package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ipfs/go-cid"
	car "github.com/ipld/go-car/v2"
	"github.com/multiformats/go-multihash"
)

const maxManifestBlocks = 200_000

type storageSyncConfig struct {
	stageRPC      *url.URL
	scratchDir    string
	transferBytes int64
	repoBytes     int64
}

func (c storageSyncConfig) configured() bool {
	return c.stageRPC != nil && c.transferBytes > 0 && c.repoBytes > 0
}

func readStorageSyncConfig(rpc *url.URL, stateDir string) (storageSyncConfig, error) {
	if os.Getenv("KINPIN_STORAGE_STAGE_RPC") == "" {
		return storageSyncConfig{}, nil
	}
	stage, err := originEnv("KINPIN_STORAGE_STAGE_RPC", "")
	if err != nil {
		return storageSyncConfig{}, err
	}
	if stage.String() == rpc.String() {
		return storageSyncConfig{}, errors.New("KINPIN_STORAGE_STAGE_RPC must point to a separate Kubo node")
	}
	cfg := storageSyncConfig{stageRPC: stage, scratchDir: filepath.Join(getenv("KINPIN_STORAGE_SCRATCH_DIR", stateDir), ".kinpin-storage")}
	cfg.transferBytes, err = strconv.ParseInt(getenv("KINPIN_STORAGE_MAX_TRANSFER_BYTES", "67108864"), 10, 64)
	if err != nil || cfg.transferBytes <= 0 || cfg.transferBytes > 1<<30 {
		return storageSyncConfig{}, errors.New("KINPIN_STORAGE_MAX_TRANSFER_BYTES must be between 1 and 1073741824")
	}
	cfg.repoBytes, err = strconv.ParseInt(os.Getenv("KINPIN_STORAGE_MAX_REPO_BYTES"), 10, 64)
	if err != nil || cfg.repoBytes <= 0 || cfg.repoBytes > maxStorageLimitBytes {
		return storageSyncConfig{}, errors.New("KINPIN_STORAGE_MAX_REPO_BYTES must be positive and within the supported byte range")
	}
	return cfg, nil
}

func (c storageSyncConfig) prepareScratch() error {
	if !c.configured() {
		return nil
	}
	if err := os.MkdirAll(c.scratchDir, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(c.scratchDir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("storage scratch path must be a local directory")
	}
	entries, err := os.ReadDir(c.scratchDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		number, prefixed := strings.CutPrefix(entry.Name(), "kinpin-quota-")
		number, suffixed := strings.CutSuffix(number, ".car")
		_, numberErr := strconv.ParseUint(number, 10, 64)
		if entry.Type().IsRegular() && prefixed && suffixed && numberErr == nil {
			if err := os.Remove(filepath.Join(c.scratchDir, entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

type stagedSnapshot struct {
	file   *os.File
	blocks blockManifest
	size   int64
}

func (archive stagedSnapshot) close() {
	name := archive.file.Name()
	_ = archive.file.Close()
	_ = os.Remove(name)
}

func (k *kuboNode) storageReady() bool {
	return k.storage.configured()
}

func (k *kuboNode) stageSnapshot(ctx context.Context, version snapshot) (*stagedSnapshot, error) {
	if !k.storageReady() {
		return nil, errStorageUnavailable
	}
	staging := *k
	staging.rpcURL = k.storage.stageRPC
	primaryID, err := k.swarmPeerID(ctx)
	if err != nil {
		return nil, err
	}
	stageID, err := staging.swarmPeerID(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errStorageUnavailable, err)
	}
	if stageID == primaryID {
		return nil, fmt.Errorf("%w: staging and hosting Kubo report the same identity", errStorageUnavailable)
	}
	file, err := os.CreateTemp(k.storage.scratchDir, "kinpin-quota-*.car")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errStorageUnavailable, err)
	}
	result := &stagedSnapshot{file: file}
	result.blocks, result.size, err = staging.readArchive(ctx, version.CID, k.storage.transferBytes, false, file)
	if err == nil {
		err = staging.verifyArchiveCoverage(ctx, version.CID, result.blocks)
	}
	if err == nil {
		err = staging.checkIndexAvailable(ctx, version)
	}
	if err != nil {
		result.close()
		return nil, err
	}
	return result, nil
}

func (k *kuboNode) checkIndexAvailable(ctx context.Context, version snapshot) error {
	query := url.Values{"arg": {path.Join(version.Path, "index.html")}, "length": {"1"}, "offline": {"true"}}
	response, err := k.storageRPC(ctx, "cat", query, nil, "")
	if err != nil {
		return fmt.Errorf("read staged snapshot index: %w", err)
	}
	defer response.Body.Close()
	if _, err := io.ReadFull(response.Body, make([]byte, 1)); err != nil {
		return fmt.Errorf("staged snapshot has no readable index: %w", err)
	}
	return nil
}

func (k *kuboNode) measureLocalStorage(ctx context.Context, root string) (blockManifest, error) {
	pinned, err := k.storageRootPinned(ctx, root)
	if err != nil {
		return nil, err
	}
	if !pinned {
		return nil, errors.New("historical snapshot root is not recursively pinned")
	}
	blocks, _, err := k.readArchive(ctx, root, k.storage.repoBytes, true, nil)
	if err != nil {
		return nil, err
	}
	if err := k.verifyArchiveCoverage(ctx, root, blocks); err != nil {
		return nil, err
	}
	return blocks, nil
}

func (k *kuboNode) verifyArchiveCoverage(ctx context.Context, root string, blocks blockManifest) error {
	var stat struct{ UniqueBlocks int }
	if err := k.rpc(ctx, "dag/stat", url.Values{"arg": {root}, "offline": {"true"}, "progress": {"false"}}, &stat); err != nil {
		return err
	}
	if len(blocks) != stat.UniqueBlocks {
		return errors.New("snapshot archive did not include all verified blocks")
	}
	return nil
}

func (k *kuboNode) readArchive(ctx context.Context, root string, limit int64, localOnly bool, dest io.Writer) (blockManifest, int64, error) {
	expected, err := cid.Decode(root)
	if err != nil {
		return nil, 0, err
	}
	query := url.Values{"arg": {root}, "progress": {"false"}}
	if localOnly {
		query.Set("local-only", "true")
	}
	response, err := k.storageRPC(ctx, "dag/export", query, nil, "")
	if err != nil {
		return nil, 0, err
	}
	defer response.Body.Close()

	if response.ContentLength > limit {
		return nil, 0, errStorageTransfer
	}
	bounded := &io.LimitedReader{R: response.Body, N: limit + 1}
	var source io.Reader = bounded
	if dest != nil {
		source = io.TeeReader(bounded, dest)
	}
	reader, err := car.NewBlockReader(source, car.MaxAllowedSectionSize(3<<20))
	if bounded.N == 0 {
		return nil, 0, errStorageTransfer
	}
	if err != nil {
		return nil, 0, fmt.Errorf("read snapshot archive: %w", err)
	}
	if reader.Version != 1 || len(reader.Roots) != 1 || storageRootKey(reader.Roots[0].String()) != storageRootKey(expected.String()) {
		return nil, 0, errors.New("snapshot archive has an unexpected root")
	}
	result := make(blockManifest)
	var count int
	for {
		block, err := reader.Next()
		if bounded.N == 0 {
			return nil, 0, errStorageTransfer
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, 0, fmt.Errorf("read snapshot block: %w", err)
		}
		count++
		if count > maxManifestBlocks {
			return nil, 0, errStorageTransfer
		}
		key := base64.RawStdEncoding.EncodeToString(block.Cid().Hash())
		result[key] = int64(len(block.RawData()))
	}
	if err := storageStreamError(response); err != nil {
		return nil, 0, err
	}
	if _, found := result[base64.RawStdEncoding.EncodeToString(expected.Hash())]; !found {
		return nil, 0, errors.New("snapshot archive omitted its root block")
	}
	return result, limit + 1 - bounded.N, nil
}

func (k *kuboNode) checkStorageRoom(ctx context.Context, bytes int64) error {
	var stat struct{ RepoSize *int64 }
	if err := k.rpc(ctx, "repo/stat", url.Values{"size-only": {"true"}}, &stat); err != nil {
		return err
	}
	if stat.RepoSize == nil || *stat.RepoSize < 0 {
		return errors.New("Kubo did not report repository size")
	}
	if bytes > max(k.storage.repoBytes-*stat.RepoSize, 0) {
		return errStorageNodeCapacity
	}
	return nil
}

func (k *kuboNode) importStagedSnapshot(ctx context.Context, version snapshot, archive *stagedSnapshot, pin bool) error {
	if _, err := archive.file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	var header bytes.Buffer
	form := multipart.NewWriter(&header)
	if _, err := form.CreateFormFile("file", "snapshot.car"); err != nil {
		return err
	}
	offset := header.Len()
	if err := form.Close(); err != nil {
		return err
	}
	parts := header.Bytes()
	body := io.MultiReader(bytes.NewReader(parts[:offset]), io.LimitReader(archive.file, archive.size), bytes.NewReader(parts[offset:]))
	query := url.Values{"pin-roots": {strconv.FormatBool(pin)}}
	if !pin {
		query.Set("stats", "true")
	}
	response, err := k.storageRPC(ctx, "dag/import", query, body, form.FormDataContentType())
	if err != nil {
		return err
	}
	defer response.Body.Close()
	var result struct {
		Root struct {
			Cid         cid.Cid
			PinErrorMsg string
		}
		Stats *struct{ BlockCount int64 }
	}
	reader := json.NewDecoder(io.LimitReader(response.Body, 64<<10))
	if err := reader.Decode(&result); err != nil {
		return fmt.Errorf("read Kubo import result: %w", err)
	}
	if reader.Decode(new(any)) != io.EOF {
		return errors.New("unexpected Kubo import results")
	}
	if err := storageStreamError(response); err != nil {
		return err
	}
	if !pin {
		if result.Stats == nil || result.Stats.BlockCount == 0 {
			return errors.New("Kubo did not confirm receiving the snapshot blocks")
		}
		return k.verifySnapshotIndex(ctx, version)
	}
	if result.Root.PinErrorMsg != "" {
		return fmt.Errorf("Kubo could not pin snapshot: %s", result.Root.PinErrorMsg)
	}
	if storageRootKey(result.Root.Cid.String()) != storageRootKey(version.CID) {
		return errors.New("Kubo did not confirm the imported root")
	}
	return nil
}

type storageRPCError struct {
	action  string
	status  int
	message string
}

func (err *storageRPCError) Error() string {
	if err.message != "" {
		return fmt.Sprintf("%s: %s", err.action, err.message)
	}
	return fmt.Sprintf("%s: HTTP %d", err.action, err.status)
}

func (k *kuboNode) storageRPC(ctx context.Context, action string, query url.Values, body io.Reader, mediaType string) (*http.Response, error) {
	endpoint := *k.rpcURL
	endpoint.Path = "/api/v0/" + action
	endpoint.RawQuery = query.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), body)
	if err != nil {
		return nil, err
	}
	if mediaType != "" {
		request.Header.Set("Content-Type", mediaType)
	}
	response, err := k.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", action, err)
	}
	if response.StatusCode != http.StatusOK {
		defer response.Body.Close()
		var details struct{ Message string }
		_ = json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&details)
		return nil, &storageRPCError{action, response.StatusCode, details.Message}
	}
	return response, nil
}

func storageStreamError(response *http.Response) error {
	if detail := response.Trailer.Get("X-Stream-Error"); detail != "" {
		return errors.New(detail)
	}
	if detail := response.Header.Get("X-Stream-Error"); detail != "" {
		return errors.New(detail)
	}
	return nil
}

func (k *kuboNode) storageRootPinned(ctx context.Context, root string) (bool, error) {
	key, err := cid.Decode(root)
	if err != nil {
		return false, err
	}
	pinned, err := k.storageExactPin(ctx, root)
	if err != nil || pinned {
		return pinned, err
	}
	// Kubo may retain the CIDv0 representation of a dag-pb pin.
	prefix := key.Prefix()
	if prefix.Version == 1 && prefix.Codec == cid.DagProtobuf &&
		prefix.MhType == multihash.SHA2_256 && prefix.MhLength == 32 {
		return k.storageExactPin(ctx, cid.NewCidV0(key.Hash()).String())
	}
	return false, nil
}

func (k *kuboNode) storageExactPin(ctx context.Context, root string) (bool, error) {
	response, err := k.storageRPC(ctx, "pin/ls", url.Values{"arg": {root}, "type": {"recursive"}, "offline": {"true"}}, nil, "")
	if err != nil {
		var rpcErr *storageRPCError
		if errors.As(err, &rpcErr) && rpcErr.status == http.StatusInternalServerError && strings.Contains(rpcErr.message, "not pinned") {
			return false, nil
		}
		return false, err
	}
	defer response.Body.Close()
	var result struct {
		Keys map[string]struct{ Type string }
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&result); err != nil {
		return false, err
	}
	if result.Keys == nil {
		return false, errors.New("Kubo did not report any pin state")
	}
	for key, pin := range result.Keys {
		if storageRootKey(key) == storageRootKey(root) && pin.Type == "recursive" {
			return true, nil
		}
	}
	return false, nil
}
