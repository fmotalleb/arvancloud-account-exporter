// Command arvancloud-account-exporter exports ArvanCloud metrics for Prometheus.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/alecthomas/kingpin/v2"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	buildinfo "github.com/prometheus/client_golang/prometheus/collectors/version"
	"github.com/prometheus/common/promslog"
	logflag "github.com/prometheus/common/promslog/flag"
	"github.com/prometheus/common/version"
	"github.com/prometheus/exporter-toolkit/web"
	webflag "github.com/prometheus/exporter-toolkit/web/kingpinflag"
)

const (
	applicationName   = "arvancloud-account-exporter"
	readHeaderTimeout = 5 * time.Second
	shutdownTimeout   = 5 * time.Second
	accountLabel      = "account"
	walletCollector   = "account.wallet"
)

type switchFlag struct {
	name  string
	value *bool
	set   bool
}

func main() {
	app := kingpin.New(applicationName, "Prometheus exporter for ArvanCloud accounts.").Version(version.Print(applicationName))
	app.HelpFlag.Short('h')
	webConfig := webflag.AddFlags(app, ":9817")
	logConfig := &promslog.Config{}
	logflag.AddFlags(app, logConfig)
	configPath := app.Flag("config.file", "Exporter account configuration file.").Default("arvancloud.yml").String()
	telemetryPath := app.Flag("web.telemetry-path", "Path under which to expose metrics.").Default("/metrics").String()
	disableDefaults := app.Flag("collector.disable-defaults", "Disable default collectors.").Bool()
	concurrency := app.Flag("collector.max-concurrent-requests", "Maximum in-flight ArvanCloud API requests across scrapes.").Default("8").Int()
	timeout := app.Flag("collector.timeout", "Maximum time spent collecting an individual scrape.").Default("10s").Duration()
	sections := catalog()
	switches, names := addCollectorFlags(app, sections)
	kingpin.MustParse(app.Parse(os.Args[1:]))
	logger := promslog.New(logConfig)

	cfg, err := loadConfig(*configPath, names)
	if err != nil {
		logger.Error("Loading configuration failed", "err", err)
		os.Exit(1)
	}
	options := collectorSelection{disableDefaults: *disableDefaults, overrides: make(map[string]bool)}
	for _, flag := range switches {
		if flag.set {
			options.overrides[flag.name] = *flag.value
		}
	}
	if *concurrency < 1 || *timeout <= 0 || !validTelemetryPath(*telemetryPath) {
		logger.Error("Invalid request concurrency, timeout, or telemetry path")
		os.Exit(1)
	}
	if *webConfig.WebConfigFile != "" {
		if err := web.Validate(*webConfig.WebConfigFile); err != nil {
			logger.Error("Invalid web configuration", "err", err)
			os.Exit(1)
		}
	}

	registry := prometheus.NewRegistry()
	registry.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		buildinfo.NewCollector("arvancloud_exporter"))
	exporter := newExporter(cfg, sections, options, *concurrency, *timeout, logger)
	mux := http.NewServeMux()
	mux.Handle("GET "+*telemetryPath, exporter.handler(registry))
	if *telemetryPath != "/" {
		mux.Handle("GET /{$}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, *telemetryPath, http.StatusFound)
		}))
	}

	logger.Info("Starting exporter", "accounts", len(cfg.Accounts), "version", version.Info())
	if err := serve(mux, webConfig, logger); err != nil {
		logger.Error("Serving failed", "err", err)
		os.Exit(1)
	}
}

func serve(handler http.Handler, webConfig *web.FlagConfig, logger *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	server := &http.Server{
		Handler: handler, ReadHeaderTimeout: readHeaderTimeout,
		BaseContext: func(_ net.Listener) context.Context { return ctx },
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			logger.Error("HTTP shutdown failed", "err", err)
		}
	}()
	err := web.ListenAndServe(server, webConfig, logger)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func validTelemetryPath(path string) bool {
	return strings.HasPrefix(path, "/") && !strings.ContainsAny(path, "{}?# \t\n\r%") &&
		!strings.Contains(path, "//") && !strings.Contains("/"+strings.Trim(path, "/")+"/", "/../") &&
		!strings.Contains("/"+strings.Trim(path, "/")+"/", "/./")
}

func addCollectorFlags(app *kingpin.Application, sections []collectorSection) ([]*switchFlag, map[string]bool) {
	names := make(map[string]bool)
	var flags []*switchFlag
	register := func(name, description string) {
		if names[name] {
			return
		}
		names[name] = true
		flag := &switchFlag{name: name}
		flag.value = app.Flag("collector."+name, description).IsSetByUser(&flag.set).Bool()
		flags = append(flags, flag)
	}
	for _, section := range sections {
		for _, name := range collectorPrefixes(section.name) {
			register(name, fmt.Sprintf("Enable or disable %s collection.", name))
		}
	}
	return flags, names
}
