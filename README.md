# ArvanCloud account exporter

A Prometheus exporter for [ArvanCloud](https://www.arvancloud.ir/en/dev/api).
Each scrape collects the enabled sections for all configured accounts. Cloud
series include the configured `account` label.

## Run

```sh
go build -o arvancloud-account-exporter .
./arvancloud-account-exporter --config.file=arvancloud.yml
curl -fsS http://localhost:9817/metrics
```

Copy [arvancloud.example.yml](arvancloud.example.yml) to `arvancloud.yml` and
configure a machine-user key for each account. Use `api_key_file` for a mounted
secret. Relative paths are resolved from the config file directory. Keys are
read from their files on each scrape. You can also set `api_key` inline. Both
accept the raw key or the `Apikey` prefix.

Grant read access for the sections the account enables. Configure `regions`
for legacy IaaS operations such as quotas and regional AI buckets. Use
`iaas_v3_regions` for v3 operations such as backup schedules and firewalls.
The v3 host takes a region such as `ir-central1`. Legacy IaaS paths use
codes such as `ir-thr-c2`. Configure explicit `containers` zone and namespace pairs for Cloud
Container. The exporter skips operations with no configured scope.

Use [prometheus.example.yml](prometheus.example.yml) as a starting point.
Flags include `--help`, `--version`, `--log.level`, `--log.format`,
`--web.listen-address` (default `:9817`), and `--web.telemetry-path` (default
`/metrics`). Use `--web.config.file` for TLS and HTTP authentication with the
[Prometheus exporter-toolkit format](https://github.com/prometheus/exporter-toolkit/blob/master/docs/web-configuration.md).

### Select collectors

All ArvanCloud collectors are disabled by default. Enable collectors in each
account's YAML or through CLI flags. A scrape with no enabled collectors
serves exporter self-metrics and makes zero ArvanCloud API requests.

The [all-collectors example](arvancloud.all-collectors.example.yml) enables every
section for one account, including wallet monitoring. Set the key file, regions,
and container namespaces to match that account.

- The account's `collectors` map accepts product, group, and section names.
  Enabling a product or group selects its summary sections. An explicit
  section setting can override its enclosing group.
- CLI switches apply to every account after YAML. Use
  `--collector.iaas.quota` to enable quota collection or
  `--no-collector.cdn.security` to disable the CDN security group.
  `--collector.disable-defaults` is accepted for compatibility.
- Set `detail: true` on an account to include resource and parent IDs on
  additional series. Higher-cost, feature-specific, and experimental sections
  can be selected individually. Run `--help` for the available names.

### Wallet

Enable `account.wallet` for accounts whose keys can read financial data. The
exporter reads the panel's `/resid/v1/wallets/me` and
`/resid/v1/wallets/me/currency` endpoints and publishes
`arvancloud_account_wallet_balance{account,currency}` using the amount returned
by the API. The wallet is disabled by default. The endpoints are undocumented.
Machine-user access, required permissions, and units still require a comparison
with an authenticated ArvanCloud dashboard. If a request fails, the balance
series is absent and the wallet collector reports failure.

## Coverage

The collector names below use the product prefix in the first column.
Sections in the last column require their own switch. Inventory metrics include counts,
reported state where available, and selected measurements. Account-wide counts
come from collection APIs. Credentials, objects' contents, customer identities,
raw events and logs, and mutation operations are excluded.

| Product | Sections enabled by product opt-in | Sections enabled individually |
| --- | --- | --- |
| `cdn` | `domains`, `dns`, `caching`, `load_balancing`, `page_rules`, `log_forwarders`, `metric_exporters`, `transport_proxy`, `response_transforms`, `reports`, `security.firewall`, `security.account_firewall`, `security.waf`, `security.ddos`, `security.rate_limiting`, `apps`, `tls`, `health_checks`, `lists` | `secondary_dns`, `plans`, `host_header_whitelist`, `acceleration`, `custom_pages`, `redirects`, `troubleshooting`, `attack_reports`, `aggregated_reports` |
| `iaas` | `servers`, `availability_zones`, `dedicated_servers`, `floating_ips`, `images`, `networks`, `ports`, `quota`, `security_groups`, `firewalls`, `server_groups`, `snapshots`, `ssh_keys`, `subnets`, `tags`, `volumes`, `backups` | `databases`, `ip_advertising`, `plans`, `reports`, `traffic_packages` |
| `storage` | `buckets`, `access_points`, `antivirus`, `bucket_downloads`, `custom_domains`, `reports`, `replication`, `migrations` | `acceleration`, `objects`, `bucket_metrics` |
| `paas` | `workloads`, `autoscaling`, `batch`, `networking`, `storage`, `quotas`, `coordination`, `rbac` | `config`, `events` |
| `vod` | `channels`, `video`, `audio`, `files`, `profiles`, `tags`, `watermarks` | `audio_tracks`, `subtitles`, `domain`, `analytics`, `reports` |
| `vads` | `channels`, `campaigns`, `ads` | `campaign_ads`, `transactions`, `domain`, `reports` |
| `live` | `streams`, `watermarks`, `metrics` | `domain`, `analytics`, `reports` |
| `aiaas` | `buckets`, `datasets`, `data_sources`, `endpoints`, `metrics`, `guardrails`, `knowledge_bases` | `models` |
| `dbaas` | `datacenters`, `instances`, `clusters`, `backups` | `resources` |
| `ec` | `functions`, `routes`, `deployments`, `reports` | `namespace`, `plans`, `applications`, `templates` |
| `account` | | `wallet` |

Some API tags only expose content or credentials. For example, the Video
Platform thumbnail section returns thumbnails, Object Storage's Users and
Temp Users sections return credential material, and Edge Computing's Env
Variables section returns variable values. The collector table covers the
available monitoring surfaces. Cloud Container uses current Kubernetes list
APIs for duplicate resource versions.

## Metrics and scrape health

- `arvancloud_<product>_resources` and
  `arvancloud_<product>_resources_by_state` give inventory totals, including
  zero on a successful empty inventory. Reported states outside the
  recognized values are grouped as `unknown`. The `kind` label identifies
  the resource and `dimension` identifies the state or measurement.
- Specific gauges use units such as bytes, CPU cores, seconds, and Unix
  timestamps. Cloud Container quota summaries show the largest reported quota
  for each resource. This avoids adding overlapping quotas together.
- Report gauges with a `kind` ending in `_1h` describe the previous hour.
  Object Storage traffic and operations use the provider's default report
  window. Reports with an unpublished unit use provider units when the unit
  cannot be inferred from the measurement contract.
- `arvancloud_scrape_collector_success{account,collector}` and
  `arvancloud_scrape_collector_duration_seconds{account,collector}` describe
  each attempted section. A denied, timed-out, malformed, or rate-limited
  request marks its section failed. The exporter omits affected aggregates and
  still returns successful results from other operations.
- Collection is bounded by `--collector.timeout` (default `10s`) and the
  Prometheus scrape timeout header when present.
  `--collector.max-concurrent-requests` (default `8`) limits outbound
  concurrency across accounts and overlapping scrapes.

The automated tests use HTTP fixtures based on the product schemas. The
coverage table describes implemented collection, and permissions and response
variations still need verification against live accounts.
