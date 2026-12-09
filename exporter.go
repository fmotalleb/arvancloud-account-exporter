package main

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const scrapeTimeoutHeader = "X-Prometheus-Scrape-Timeout-Seconds"

var (
	collectorSuccess = prometheus.NewDesc("arvancloud_scrape_collector_success",
		"Whether the account collector completed all its operations successfully.", []string{accountLabel, "collector"}, nil)
	collectorDuration = prometheus.NewDesc("arvancloud_scrape_collector_duration_seconds",
		"Time spent collecting an ArvanCloud section.", []string{accountLabel, "collector"}, nil)
	walletBalance = prometheus.NewDesc("arvancloud_account_wallet_balance",
		"Current wallet balance in the indicated currency.", []string{accountLabel, "currency"}, nil)
)

type exporter struct {
	config    config
	sections  []collectorSection
	selection collectorSelection
	client    apiClient
	timeout   time.Duration
	logger    *slog.Logger
}

func newExporter(cfg config, sections []collectorSection, selection collectorSelection,
	concurrency int, timeout time.Duration, logger *slog.Logger,
) *exporter {
	return &exporter{
		config: cfg, sections: sections, selection: selection, timeout: timeout, logger: logger,
		client: apiClient{
			http: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			}},
			slots: make(chan struct{}, concurrency),
		},
	}
}

func (e *exporter) handler(process prometheus.Gatherer) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), scrapeBudget(r.Header.Get(scrapeTimeoutHeader), e.timeout))
		defer cancel()
		registry := prometheus.NewRegistry()
		registry.MustRegister(scrapeCollector{ctx: ctx, exporter: e})
		promhttp.HandlerFor(prometheus.Gatherers{process, registry}, promhttp.HandlerOpts{}).ServeHTTP(w, r)
	})
}

func scrapeBudget(header string, limit time.Duration) time.Duration {
	seconds, err := strconv.ParseFloat(header, 64)
	if err != nil || !(seconds > 0 && seconds <= limit.Seconds()) {
		return limit
	}
	const responseReserve = 500 * time.Millisecond
	const reserveDivisor = 10
	budget := time.Duration(seconds * float64(time.Second))
	return budget - min(responseReserve, budget/reserveDivisor)
}

type scrapeCollector struct {
	ctx      context.Context
	exporter *exporter
}

func (scrapeCollector) Describe(chan<- *prometheus.Desc) {}

func (s scrapeCollector) Collect(out chan<- prometheus.Metric) {
	var active sync.WaitGroup
	for _, account := range s.exporter.config.Accounts {
		auth, authErr := account.authorization()
		api := &apiScrape{client: s.exporter.client, auth: auth, pages: make(map[string]*apiPage), now: time.Now().UTC()}
		for _, section := range s.exporter.sections {
			if !s.exporter.selection.enabled(section, account) || !applicable(section, account) {
				continue
			}
			active.Go(func() {
				s.collectSection(account, api, authErr, section, out)
			})
		}
	}
	active.Wait()
}

func applicable(section collectorSection, account accountConfig) bool {
	for _, operation := range section.operations {
		if len(account.scopes(operation.scope)) > 0 {
			return true
		}
	}
	return section.name == walletCollector
}

func (s scrapeCollector) collectSection(account accountConfig, api *apiScrape, authErr error,
	section collectorSection, out chan<- prometheus.Metric,
) {
	start := time.Now()
	success := false
	switch {
	case authErr != nil:
		s.exporter.logger.Warn("Reading account credential failed", accountLabel, account.Name, "collector", section.name, "err", authErr)
	case section.name == walletCollector:
		metric, err := collectWallet(s.ctx, api, account.Name)
		if err == nil {
			out <- metric
			success = true
		} else {
			s.exporter.logger.Warn("Wallet collection failed", accountLabel, account.Name, "err", err)
		}
	default:
		success = s.collectOperations(account, api, section, out)
	}
	out <- prometheus.MustNewConstMetric(collectorSuccess, prometheus.GaugeValue, boolValue(success), account.Name, section.name)
	out <- prometheus.MustNewConstMetric(collectorDuration, prometheus.GaugeValue, time.Since(start).Seconds(), account.Name, section.name)
}

func (s scrapeCollector) collectOperations(account accountConfig, api *apiScrape, section collectorSection,
	out chan<- prometheus.Metric,
) bool {
	product, _, _ := strings.Cut(section.name, ".")
	success := true
	for _, operation := range section.operations {
		for _, scope := range account.scopes(operation.scope) {
			metrics := metricSet{account: account.Name, scope: scope, product: product, detail: account.Detail, values: make(map[metricKey]statistic)}
			if err := operation.collect(s.ctx, api, scope, &metrics); err != nil {
				s.exporter.logger.Warn("ArvanCloud collection failed", accountLabel, account.Name, "collector", section.name,
					"operation", operation.name, "region", scope.region, "namespace", scope.namespace, "err", err)
				success = false
				continue
			}
			metrics.emit(out)
		}
	}
	return success
}
