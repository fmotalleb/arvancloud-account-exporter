package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxResponseBytes = 16 << 20
	pageSize         = 100
	maxPages         = 1000
)

type object = map[string]any

type apiClient struct {
	http  *http.Client
	slots chan struct{}
}

func (c apiClient) get(ctx context.Context, endpoint, auth string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, errors.New("invalid API request URL")
	}
	request.Header.Set("Authorization", auth)
	request.Header.Set("Accept", "application/json, text/plain;q=0.9")
	request.Header.Set("User-Agent", applicationName)
	select {
	case c.slots <- struct{}{}:
		defer func() { <-c.slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	response, err := c.http.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("API transport failed")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("API returned HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return nil, errors.New("reading API response failed")
	}
	if len(body) > maxResponseBytes {
		return nil, errors.New("API response exceeds size limit")
	}
	return body, nil
}

type apiPage struct {
	value any
	err   error
	ready chan struct{}
}

// apiScrape shares identical requests across the collectors for one account.
type apiScrape struct {
	client apiClient
	auth   string
	now    time.Time
	mu     sync.Mutex
	pages  map[string]*apiPage
}

func (a *apiScrape) json(ctx context.Context, endpoint string) (any, error) {
	body, err := a.client.get(ctx, endpoint, a.auth)
	if err != nil {
		return nil, err
	}
	return decodeJSON(body)
}

func (a *apiScrape) sharedJSON(ctx context.Context, endpoint string) (any, error) {
	a.mu.Lock()
	page, exists := a.pages[endpoint]
	if !exists {
		page = &apiPage{ready: make(chan struct{})}
		a.pages[endpoint] = page
	}
	a.mu.Unlock()
	if exists {
		select {
		case <-page.ready:
			return page.value, page.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	defer close(page.ready)
	page.value, page.err = a.json(ctx, endpoint)
	return page.value, page.err
}

func decodeJSON(body []byte) (any, error) {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil || !errors.Is(decoder.Decode(new(any)), io.EOF) {
		return nil, errors.New("invalid JSON response")
	}
	for _, path := range []string{"error", "errors"} {
		switch field := lookup(value, path).(type) {
		case string:
			if field != "" {
				return nil, errors.New("API returned an error payload")
			}
		case []any:
			if len(field) != 0 {
				return nil, errors.New("API returned an error payload")
			}
		case object:
			if len(field) != 0 {
				return nil, errors.New("API returned an error payload")
			}
		}
	}
	return value, nil
}

type pagination uint8

const (
	unpaged pagination = iota
	numbered
	camelNumbered
	kubernetes
	objectToken
)

func (a *apiScrape) list(ctx context.Context, endpoint string, source listSource) ([]object, error) {
	target, err := url.Parse(endpoint)
	if err != nil {
		return nil, errors.New("invalid list URL")
	}
	query := target.Query()
	var result []object
	var token string
	for page := 1; page <= maxPages; page++ {
		setPage(query, source.pagination, page, token)
		target.RawQuery = query.Encode()
		read := a.json
		if sharedInventory(source.path) {
			read = a.sharedJSON
		}
		value, err := read(ctx, target.String())
		if err != nil {
			return nil, err
		}
		items, err := source.rows(value)
		if err != nil {
			return nil, err
		}
		result = append(result, items...)
		next, more := nextPage(value, source.pagination, page, len(result))
		if !more {
			return result, nil
		}
		if next != "" && next == token {
			return nil, errors.New("API repeated a pagination token")
		}
		token = next
	}
	return nil, errors.New("API exceeded pagination limit")
}

func setPage(query url.Values, mode pagination, page int, token string) {
	switch mode {
	case numbered, camelNumbered:
		key := "per_page"
		if mode == camelNumbered {
			key = "perPage"
		}
		query.Set(key, strconv.Itoa(pageSize))
		query.Set("page", strconv.Itoa(page))
	case kubernetes:
		query.Set("limit", strconv.Itoa(pageSize))
		if token != "" {
			query.Set("continue", token)
		}
	case objectToken:
		if token != "" {
			query.Set("continuationToken", token)
		}
	}
}

func nextPage(value any, mode pagination, page, seen int) (string, bool) {
	switch mode {
	case kubernetes:
		token, _ := lookup(value, "metadata.continue").(string)
		return token, token != ""
	case objectToken:
		token, _ := lookup(value, "meta.pagination.nextPageToken").(string)
		return token, token != ""
	case numbered, camelNumbered:
		return "", hasAnotherPage(value, page, seen)
	default:
		return "", false
	}
}

func hasAnotherPage(value any, page, seen int) bool {
	for _, path := range []string{"meta.last_page", "meta.total_page", "meta.pagination.lastPage", "meta.pagination.total_pages", "pagination.last_page", "last_page"} {
		if last, ok := number(lookup(value, path)); ok {
			return last > float64(page)
		}
	}

	for _, path := range []string{"meta.total", "meta.pagination.totalItems", "meta.pagination.total", "pagination.total", "total"} {
		if total, ok := number(lookup(value, path)); ok {
			return total > float64(seen)
		}
	}

	for _, path := range []string{"links.next", "meta.links.next", "meta.pagination.links.next", "meta.pagination.next", "next"} {
		switch link := lookup(value, path).(type) {
		case string:
			if link != "" {
				return true
			}
		case json.Number:
			if next, ok := number(link); ok && next > float64(page) {
				return true
			}
		}
	}
	return false
}

func lookup(value any, path string) any {
	if path == "" {
		return value
	}
	for _, part := range strings.Split(path, ".") {
		fields, ok := value.(object)
		if !ok {
			return nil
		}
		value = fields[part]
	}
	return value
}

func endpoint(template string, scope scope, parent string) string {
	return strings.NewReplacer("{region}", url.PathEscape(scope.region), "{namespace}",
		url.PathEscape(scope.namespace), "{id}", url.PathEscape(parent)).Replace(template)
}

func firstString(value any, paths string) string {
	for path := range strings.SplitSeq(paths, "|") {
		if s, ok := lookup(value, path).(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func sharedInventory(path string) bool {
	switch path {
	case cdnAPI + "/domains", iaasV3 + "/servers", iaasAPI + "/servers", iaasAPI + "/networks",
		iaasV3 + "/backup-schedules", storageAPI + "/buckets", storageAPI + "/av",
		vodAPI + "/channels", vodAPI + "/channels/{id}/videos",
		vadsAPI + "/channels", vadsAPI + "/channels/{id}/ads", vadsAPI + "/channels/{id}/campaigns",
		liveAPI + "/streams", aiAPI + "/endpoints", dbAPI + "/instances", edgeAPI + "/edge-computes":
		return true
	default:
		return false
	}
}
