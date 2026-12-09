package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alecthomas/kingpin/v2"
	"github.com/prometheus/client_golang/prometheus"
)

const (
	fixtureAccount = "prod"
	emptyInventory = `{"data":[]}`
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func respond(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}

func scrapeFixture(t *testing.T, accounts []accountConfig, selections map[string]bool, transport roundTripFunc, timeout string) string {
	t.Helper()
	exporter := newExporter(config{Accounts: accounts}, catalog(), collectorSelection{
		overrides: selections,
	}, 4, time.Second, slog.New(slog.NewTextHandler(io.Discard, nil)))
	exporter.client.http.Transport = transport
	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil)
	request.Header.Set(scrapeTimeoutHeader, timeout)
	exporter.handler(prometheus.NewRegistry()).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("scrape returned %d: %s", recorder.Code, recorder.Body)
	}
	return recorder.Body.String()
}

func TestScrapeRequiresOptIn(t *testing.T) {
	account := accountConfig{
		Name: fixtureAccount, APIKey: "fixture-prod", Detail: true, Regions: []string{"ir-thr-c2"},
		IaaSV3Regions: []string{"ir-central1"}, Containers: []containerScope{{"ir-tbz-sh1", fixtureAccount}},
	}
	body := scrapeFixture(t, []accountConfig{account}, nil, func(r *http.Request) (*http.Response, error) {
		t.Errorf("unselected collector requested %s", r.URL.Path)
		return respond(http.StatusForbidden, ""), nil
	}, "")
	if strings.Contains(body, "arvancloud_") {
		t.Fatalf("unexpected cloud metrics without opt-in: %s", body)
	}
}

func TestProductScrape(t *testing.T) {
	accounts := []accountConfig{
		{
			Name: fixtureAccount, APIKey: "fixture-prod", Detail: true, Regions: []string{"ir-thr-c2"},
			IaaSV3Regions: []string{"ir-central1"}, Containers: []containerScope{{"ir-tbz-sh1", fixtureAccount}},
		},
		{Name: "stage", APIKey: "fixture-stage"},
	}
	selections := map[string]bool{
		"cdn.domains": true, "cdn.dns": true, "iaas.quota": true, "iaas.servers": true, "storage.reports": true,
		"paas.quotas": true, "vod.channels": true, "vads.channels": true, "live.streams": true,
		"aiaas.metrics": true, "dbaas.instances": true, "ec.reports": true,
	}
	fixtures := map[string]string{
		"/cdn/4.0/domains/one.example/dns-records":                        `{"data":[{"id":"record-a"}],"meta":{"last_page":1}}`,
		"/cdn/4.0/domains/two.example/dns-records":                        emptyInventory,
		"/cdn/4.0/domains/transfer":                                       emptyInventory,
		"/cdn/4.0/domains/claims":                                         `[]`,
		"/ecc/v1/regions/ir-thr-c2/servers":                               `{"data":[{"id":"legacy","status":"ACTIVE","flavor":{"vcpus":2}}]}`,
		"/v3/servers":                                                     `{"data":[{"id":"server","state":"ACTIVE","flavor":{"cpuCores":4}}],"meta":{"pagination":{"totalItems":1}}}`,
		"/ecc/v1/regions/ir-thr-c2/quota":                                 `{"max_total_cores":{"unlimited":false,"value":20},"total_cores_used":9}`,
		"/v1/reports/storage":                                             `{"data":{"storageBytes":120,"objectsCount":3,"maxBucketsCount":12}}`,
		"/v1/reports/traffic":                                             `{"data":{"uploadBytes":112,"bypassTrafficBytes":2,"cachedTrafficBytes":8}}`,
		"/v1/reports/operations":                                          `{"data":[{"category":"get","successfulOpsCount":5,"totalOpsCount":6}]}`,
		"/caas/v2/zones/ir-tbz-sh1/api/v1/namespaces/prod/resourcequotas": `{"items":[{"metadata":{"uid":"q-1"},"status":{"hard":{"requests.cpu":"1500m","requests.memory":"2Gi"}}}]}`,
		"/caas/v2/zones/ir-tbz-sh1/api/v1/namespaces/prod/limitranges":    `{"items":[]}`,
		"/vod/2.0/channels":                                               `{"data":[{"id":"v-1"}],"meta":{"pagination":{"total":1,"total_pages":1}}}`,
		"/vads/2.0/channels":                                              emptyInventory,
		"/live/2.0/streams":                                               `{"data":[{"id":"l-1","status":"push_ready"}],"meta":{"pagination":{"total":1,"page":1,"per_page":100}}}`,
		"/ai/v1/endpoints":                                                `{"data":[{"id":"ai-1","metrics":[{"name":"consumedInTokensTotal","value":124}]}],"error":[]}`,
		"/dbaas/v2/instances":                                             `{"data":[{"id":"db-1","status":"ACTIVE","flavor":{"cpu":2,"ramSizeGigaBytes":1}}],"meta":{"pagination":{"current":1,"lastPage":1}}}`,
		"/ec/v1/reports/requests":                                         `{"categories":["2026-06-15T10:00:00Z"],"series":[{"name":"requests","data":[10,20]}]}`,
	}
	var calls sync.Map
	transport := func(r *http.Request) (*http.Response, error) {
		auth := r.Header.Get("Authorization")
		if auth != "Apikey fixture-prod" && auth != "Apikey fixture-stage" {
			t.Error("wrong authorization header")
		}
		if r.URL.Path == "/cdn/4.0/domains" {
			page := r.URL.Query().Get("page")
			key := auth + " " + page
			if _, loaded := calls.LoadOrStore(key, true); loaded {
				t.Errorf("domain page %s fetched more than once for an account", page)
			}
			return domainsFixture(auth, page), nil
		}
		if r.URL.Path == "/v3/servers" && r.URL.Host != "ecc.ir-central1.arvanapis.ir" {
			t.Errorf("unexpected IaaS v3 host %s", r.URL.Host)
		}
		if body, ok := fixtures[r.URL.Path]; ok {
			return respond(http.StatusOK, body), nil
		}
		t.Errorf("unexpected request to %s", r.URL.Path)
		return respond(http.StatusNotFound, ""), nil
	}

	body := scrapeFixture(t, accounts, selections, transport, "1")
	substrings := []string{
		`arvancloud_cdn_resources{account="prod",dimension="",kind="domains",namespace="",parent_id="",region="",resource_id=""} 2`,
		`arvancloud_cdn_resources{account="stage",dimension="",kind="domains",namespace="",parent_id="",region="",resource_id=""} 0`,
		`arvancloud_cdn_resources{account="prod",dimension="",kind="dns_records",namespace="",parent_id="one.example",region="",resource_id="record-a"} 1`,
		`arvancloud_iaas_quota_cores{account="prod",dimension="limit",kind="cores",namespace="",parent_id="",region="ir-thr-c2",resource_id=""} 20`,
		`arvancloud_iaas_cpu_cores{account="prod",dimension="",kind="servers",namespace="",parent_id="",region="ir-central1",resource_id=""} 4`,
		`arvancloud_iaas_cpu_cores{account="prod",dimension="",kind="legacy_servers",namespace="",parent_id="",region="ir-thr-c2",resource_id=""} 2`,
		`arvancloud_storage_usage_bytes{account="prod",dimension="",kind="storage",namespace="",parent_id="",region="",resource_id=""} 120`,
		`arvancloud_paas_quota_cores{account="prod",dimension="limit",kind="requests.cpu",namespace="prod",parent_id="",region="ir-tbz-sh1",resource_id=""} 1.5`,
		`arvancloud_scrape_collector_success{account="prod",collector="vod.channels"} 1`,
		`arvancloud_scrape_collector_success{account="prod",collector="vads.channels"} 1`,
		`kind="streams",namespace="",parent_id="",region="",resource_id="l-1"} 1`,
		`arvancloud_aiaas_tokens{account="prod",dimension="input",kind="endpoint_tokens",namespace="",parent_id="",region="",resource_id=""} 124`,
		`kind="instances",namespace="",parent_id="",region="",resource_id="db-1"}`,
		`arvancloud_ec_requests{account="prod",dimension="",kind="edge_1h",namespace="",parent_id="",region="",resource_id=""} 30`,
	}
	for _, substring := range substrings {
		if !strings.Contains(body, substring) {
			t.Errorf("missing sample %s", substring)
		}
	}
	if strings.Contains(body, `collector="account.wallet"`) {
		t.Error("disabled wallet collector appeared in scrape")
	}
}

func domainsFixture(auth, page string) *http.Response {
	switch {
	case auth == "Apikey fixture-stage":
		return respond(http.StatusOK, `{"data":[],"meta":{"last_page":1}}`)
	case page == "1":
		return respond(http.StatusOK, `{"data":[{"domain":"one.example","status":"active"}],"meta":{"last_page":2}}`)
	default:
		return respond(http.StatusOK, `{"data":[{"domain":"two.example","status":"pending"}],"meta":{"last_page":2}}`)
	}
}

func TestWallet(t *testing.T) {
	for _, tc := range []struct {
		name, response, currency, value string
		status                          int
	}{
		{"positive", `{"data":{"totalBalance":4100}}`, `{"data":{"currency":"irr"}}`, "4100", 200},
		{"zero", `{"data":{"totalBalance":"0"}}`, `{"data":{"currency":"EUR"}}`, "0", 200},
		{"negative", `{"data":{"totalBalance":-99,"isNegative":true}}`, `{"data":{"currency":"rub"}}`, "-99", 200},
		{"negative flag", `{"data":{"total_balance":99,"is_negative":true}}`, `{"data":{"currency":"rub"}}`, "-99", 200},
		{"forbidden", `{}`, `{}`, "", 403},
		{"bad currency", `{"data":{"totalBalance":3}}`, `{"data":{}}`, "", 200},
		{"bad balance", `{"data":{"totalBalance":"NaN"}}`, `{"data":{"currency":"irr"}}`, "", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := func(r *http.Request) (*http.Response, error) {
				switch r.URL.String() {
				case walletURL:
					return respond(tc.status, tc.response), nil
				case walletURL + "/currency":
					return respond(http.StatusOK, tc.currency), nil
				default:
					t.Errorf("unexpected request %s", r.URL)
					return respond(http.StatusNotFound, ""), nil
				}
			}
			body := scrapeFixture(t, []accountConfig{{Name: fixtureAccount, APIKey: "fixture"}}, map[string]bool{walletCollector: true}, transport, "")
			if tc.value == "" {
				if strings.Contains(body, "arvancloud_account_wallet_balance") ||
					!strings.Contains(body, `arvancloud_scrape_collector_success{account="prod",collector="account.wallet"} 0`) {
					t.Fatalf("expected failed wallet collection: %s", body)
				}
				return
			}
			currency := strings.ToUpper(firstString(mustJSON(t, tc.currency), "data.currency"))
			sample := fmt.Sprintf("arvancloud_account_wallet_balance{account=\"prod\",currency=%q} %s\n", currency, tc.value)
			if !strings.Contains(body, sample) {
				t.Errorf("missing sample %s", sample)
			}
		})
	}
}

func mustJSON(t *testing.T, body string) any {
	t.Helper()
	value, err := decodeJSON([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestPartialFailures(t *testing.T) {
	calls := func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/cdn/4.0/domains":
			if r.URL.Query().Get("page") == "2" {
				return respond(http.StatusTooManyRequests, ""), nil
			}
			return respond(http.StatusOK, `{"data":[{"id":"one","domain":"one.example"}],"meta":{"last_page":2}}`), nil
		case "/vod/2.0/channels":
			<-r.Context().Done()
			return nil, r.Context().Err()
		case "/cdn/4.0/domains/transfer", "/cdn/4.0/domains/claims", "/live/2.0/streams":
			return respond(http.StatusOK, emptyInventory), nil
		default:
			return nil, errors.New("unexpected request")
		}
	}
	body := scrapeFixture(t, []accountConfig{{Name: "p", APIKey: "key"}},
		map[string]bool{"cdn.domains": true, "vod.channels": true, "live.streams": true}, calls, "0.2")
	if strings.Contains(body, `kind="domains"`) ||
		!strings.Contains(body, `collector="cdn.domains"} 0`) ||
		!strings.Contains(body, `collector="vod.channels"} 0`) ||
		!strings.Contains(body, `collector="live.streams"} 1`) {
		t.Fatalf("unexpected partial result: %s", body)
	}
}

func TestKubernetesPagination(t *testing.T) {
	api := apiScrape{
		client: apiClient{
			slots: make(chan struct{}, 1),
			http: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Query().Get("continue") == "second" {
					return respond(http.StatusOK, `{"items":[{"metadata":{"name":"two"}}]}`), nil
				}
				return respond(http.StatusOK, `{"items":[{"metadata":{"name":"one"}}],"metadata":{"continue":"second"}}`), nil
			})},
		},
	}
	source := list("https://example.test/pods", "items", "metadata.name", "status.phase", kubernetes)
	rows, err := api.list(t.Context(), source.path, source)
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows = %v, error = %v", rows, err)
	}
}

func TestSelection(t *testing.T) {
	app := kingpin.New("fixture", "")
	flags, names := addCollectorFlags(app, catalog())
	_, err := app.Parse([]string{"--no-collector.cdn.security", "--collector.cdn.security.waf", "--collector.iaas.quota"})
	if err != nil {
		t.Fatal(err)
	}
	selection := collectorSelection{overrides: make(map[string]bool)}
	for _, flag := range flags {
		if flag.set {
			selection.overrides[flag.name] = *flag.value
		}
	}
	account := accountConfig{Collectors: map[string]bool{"cdn.security.ddos": true, walletCollector: true}}
	want := map[string]bool{"cdn.security.waf": true, "iaas.quota": true, walletCollector: true}
	for _, section := range catalog() {
		if selection.enabled(section, account) != want[section.name] {
			t.Errorf("wrong selection for %s", section.name)
		}
	}
	assertConfig(t, names)
}

func assertConfig(t *testing.T, names map[string]bool) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "key"), []byte("apikey fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "test.yml")
	if err := os.WriteFile(path, []byte("accounts:\n  - name: p\n    api_key_file: key\n    collectors:\n      account.wallet: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(path, names)
	if err != nil {
		t.Fatal(err)
	}
	if key, err := cfg.Accounts[0].authorization(); err != nil || key != "Apikey fixture" {
		t.Fatalf("authorization failed: %v", err)
	}
	for _, body := range []string{
		"accounts: [{name: p, api_key: key, collectors: {missing: true}}]",
		"accounts: [{name: p, api_key: key}, {name: p, api_key: second}]",
		"accounts: [{name: p, api_key: key, unknown_property: true}]",
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadConfig(path, names); err == nil {
			t.Error("expected invalid config to be rejected")
		}
	}
}

func TestRequestCancellationWhileQueued(t *testing.T) {
	client := apiClient{slots: make(chan struct{}, 1)}
	client.slots <- struct{}{}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := client.get(ctx, "https://example.test", "Apikey fixture")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled request, got %v", err)
	}
}
