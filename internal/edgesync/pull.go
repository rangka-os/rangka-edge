package edgesync

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Reference data for the device (contract 0058 §7, kernel side of 0006 §4).
//
//   - GET /api/v1/edge/config answers {version, outlet, device, screens, data_sets, naming, sync}; version is also the
//     ETag, so If-None-Match with it answers 304 and nothing is sent.
//   - GET /api/v1/edge/data/<set>?cursor= answers {items: [{name, deleted, row}], next_cursor, done} in pages; no
//     cursor starts a full copy. A device swaps its copy of a set only once done is true (0006 §4).

// Config is what the device needs from /edge/config; Raw keeps the whole answer, so fields this agent does not read
// (naming, screens, outlet fields) still reach the screen it serves.
type Config struct {
	Version  string          `json:"version"`
	DataSets []string        `json:"data_sets"`
	Sync     SyncSettings    `json:"sync"`
	Raw      json.RawMessage `json:"-"`
}

// DataItem is one row of a data set.
type DataItem struct {
	Name    string          `json:"name"`
	Deleted bool            `json:"deleted"`
	Row     json.RawMessage `json:"row"`
}

// DataPage is one page of a data set.
type DataPage struct {
	Items      []DataItem `json:"items"`
	NextCursor string     `json:"next_cursor"`
	Done       bool       `json:"done"`
}

// Config fetches /edge/config. With etag set and the kernel's version unchanged it answers notModified true and an
// empty Config.
func (c *Client) Config(ctx context.Context, etag string) (cfg Config, notModified bool, err error) {
	h := http.Header{}
	if etag != "" {
		h.Set("If-None-Match", `"`+strings.Trim(etag, `"`)+`"`)
	}
	data, status, err := c.get(ctx, "/config", h)
	if err != nil {
		return Config{}, false, err
	}
	if status == http.StatusNotModified {
		return Config{}, true, nil
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, false, fmt.Errorf("%w: bad config: %w", ErrUnknownOutcome, err)
	}
	if cfg.Version == "" {
		return Config{}, false, fmt.Errorf("%w: config without version", ErrUnknownOutcome)
	}
	cfg.Raw = json.RawMessage(data)
	return cfg, false, nil
}

// Data fetches one page of a data set; an empty cursor starts the set from its first row.
func (c *Client) Data(ctx context.Context, set, cursor string) (DataPage, error) {
	if set == "" || strings.ContainsAny(set, "/?#") {
		return DataPage{}, fmt.Errorf("edgesync: bad data set name %q", set)
	}
	path := "/data/" + url.PathEscape(set)
	if cursor != "" {
		path += "?cursor=" + url.QueryEscape(cursor)
	}
	data, _, err := c.get(ctx, path, nil)
	if err != nil {
		return DataPage{}, err
	}
	var p DataPage
	if err := json.Unmarshal(data, &p); err != nil {
		return DataPage{}, fmt.Errorf("%w: bad data page: %w", ErrUnknownOutcome, err)
	}
	if !p.Done && p.NextCursor == "" {
		return DataPage{}, fmt.Errorf("%w: data page of %s neither done nor with a next cursor", ErrUnknownOutcome, set)
	}
	return p, nil
}

func (c *Client) get(ctx context.Context, path string, h http.Header) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.BaseURL, "/")+BasePath+path, nil)
	if err != nil {
		return nil, 0, err
	}
	for k, v := range h {
		req.Header[k] = v
	}
	req.Header.Set(VersionHeader, Version)
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	hc := c.HTTP
	if hc == nil {
		hc = defaultHTTP
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, 0, fmt.Errorf("%w: reading response: %w", ErrUnknownOutcome, err)
	}
	if resp.StatusCode == http.StatusNotModified {
		return nil, resp.StatusCode, nil
	}
	if resp.StatusCode/100 != 2 {
		return nil, resp.StatusCode, httpError(resp, data)
	}
	return data, resp.StatusCode, nil
}
