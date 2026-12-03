package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
)

type siteNode interface {
	resolve(context.Context, string) (snapshot, error)
	ensTarget(context.Context, string, bool) (string, error)
	pinAndVerify(context.Context, snapshot) error
}

type kuboNode struct {
	rpcURL      *url.URL
	gatewayURL  *url.URL
	gatewayHost string
	client      *http.Client
}

func (k *kuboNode) swarmPeerID(ctx context.Context) (string, error) {
	var identity struct{ ID string }
	if err := k.rpc(ctx, "id", nil, &identity); err != nil {
		return "", err
	}
	if identity.ID == "" {
		return "", fmt.Errorf("Kubo returned no peer ID")
	}
	return identity.ID, nil
}

func (k *kuboNode) resolve(ctx context.Context, source string) (snapshot, error) {
	name := "/ipns/" + source
	var ensTarget string
	if strings.HasSuffix(source, ".eth") {
		var err error
		ensTarget, err = k.ensTarget(ctx, source, true)
		if err != nil {
			return snapshot{}, err
		}
		if !strings.HasPrefix(ensTarget, "/ipfs/") && !strings.HasPrefix(ensTarget, "/ipns/") {
			return snapshot{}, fmt.Errorf("ENS did not resolve to an IPFS or IPNS path")
		}
		name = ensTarget
	}
	if !strings.HasPrefix(name, "/ipfs/") {
		var err error
		name, err = k.resolveName(ctx, name, true, true)
		if err != nil {
			return snapshot{}, err
		}
	}
	version, err := snapshotFromPath(name)
	version.ensTarget = ensTarget
	return version, err
}

func (k *kuboNode) ensTarget(ctx context.Context, source string, fresh bool) (string, error) {
	return k.resolveName(ctx, "/ipns/"+source, false, fresh)
}

func (k *kuboNode) resolveName(ctx context.Context, name string, recursive, fresh bool) (string, error) {
	var result struct{ Path string }
	err := k.rpc(ctx, "name/resolve", url.Values{
		"arg":       {name},
		"recursive": {strconv.FormatBool(recursive)},
		"nocache":   {strconv.FormatBool(fresh)},
	}, &result)
	return result.Path, err
}

func (k *kuboNode) pinAndVerify(ctx context.Context, version snapshot) error {
	var pin struct{ Pins []string }
	err := k.rpc(ctx, "pin/add", url.Values{
		"arg":       {version.CID},
		"recursive": {"true"},
		"progress":  {"false"},
	}, &pin)
	if err != nil {
		return err
	}
	if len(pin.Pins) != 1 || pin.Pins[0] != version.CID {
		return fmt.Errorf("Kubo did not confirm the requested pin")
	}

	var dag struct{ UniqueBlocks uint64 }
	err = k.rpc(ctx, "dag/stat", url.Values{
		"arg":      {"/ipfs/" + version.CID},
		"offline":  {"true"},
		"progress": {"false"},
	}, &dag)
	if err != nil {
		return err
	}
	if dag.UniqueBlocks == 0 {
		return fmt.Errorf("Kubo found no local blocks for the snapshot")
	}

	indexURL := *k.gatewayURL
	indexURL.Path = path.Join(version.Path, "index.html")
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, indexURL.String(), nil)
	if err != nil {
		return err
	}
	request.Host = k.gatewayHost
	request.Header.Set("Range", "bytes=0-0")
	response, err := k.client.Do(request)
	if err != nil {
		return fmt.Errorf("read snapshot index: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("snapshot index returned HTTP %d", response.StatusCode)
	}
	mediaType, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if mediaType != "text/html" {
		return fmt.Errorf("snapshot index must be served as text/html")
	}
	if _, err := io.ReadFull(response.Body, make([]byte, 1)); err != nil {
		return fmt.Errorf("snapshot index has no readable content: %w", err)
	}
	return nil
}

func (k *kuboNode) rpc(ctx context.Context, action string, query url.Values, result any) error {
	endpoint := *k.rpcURL
	endpoint.Path = "/api/v0/" + action
	endpoint.RawQuery = query.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), nil)
	if err != nil {
		return err
	}
	response, err := k.client.Do(request)
	if err != nil {
		return fmt.Errorf("%s: %w", action, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		var details struct{ Message string }
		_ = json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&details)
		if details.Message != "" {
			return fmt.Errorf("%s: %s", action, details.Message)
		}
		return fmt.Errorf("%s: HTTP %d", action, response.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(result); err != nil {
		return fmt.Errorf("%s: decode Kubo response: %w", action, err)
	}
	return nil
}
