package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/prometheus/client_golang/prometheus"
)

type scope struct {
	region    string
	namespace string
}

type scopeKind uint8

const (
	accountScope scopeKind = iota
	regionScope
	iaasV3Scope
	namespaceScope
)

type collectorSection struct {
	name             string
	enabledWithGroup bool
	operations       []operation
}

type operation struct {
	countChildren bool
	name          string
	scope         scopeKind
	path          string
	parent        *listSource
	read          func(context.Context, *apiScrape, string, position, *metricSet) error
}

type listSource struct {
	path       string
	items      string
	id         string
	state      string
	pagination pagination
}

func (s listSource) rows(value any) ([]object, error) {
	for path := range strings.SplitSeq(s.items, "|") {
		if rows, ok := lookup(value, path).([]any); ok {
			result := make([]object, 0, len(rows))
			for _, row := range rows {
				item, ok := row.(object)
				if !ok {
					return nil, errors.New("invalid item in API response")
				}
				result = append(result, item)
			}
			return result, nil
		}
	}
	return nil, errors.New("API response is missing its inventory list")
}

type position struct {
	id     string
	parent string
}

func (a accountConfig) scopes(kind scopeKind) []scope {
	switch kind {
	case regionScope:
		return regionScopes(a.Regions)
	case iaasV3Scope:
		return regionScopes(a.IaaSV3Regions)
	case namespaceScope:
		result := make([]scope, 0, len(a.Containers))
		for _, container := range a.Containers {
			result = append(result, scope{region: container.Zone, namespace: container.Namespace})
		}
		return result
	default:
		return []scope{{}}
	}
}

func regionScopes(regions []string) []scope {
	result := make([]scope, 0, len(regions))
	for _, region := range regions {
		result = append(result, scope{region: region})
	}
	return result
}

func (o operation) collect(ctx context.Context, api *apiScrape, scope scope, metrics *metricSet) error {
	if o.parent == nil {
		return o.read(ctx, api, endpoint(o.path, scope, ""), position{}, metrics)
	}
	rows, err := api.list(ctx, endpoint(o.parent.path, scope, ""), *o.parent)
	if err != nil {
		return fmt.Errorf("listing parent resources: %w", err)
	}
	if o.countChildren {
		metrics.add("resources", o.name, "", 0, sum, position{})
	}
	seen := make(map[string]bool)
	for _, row := range rows {
		id := firstString(row, o.parent.id)
		if id == "" || id == "." || id == ".." {
			return errors.New("missing or invalid parent resource identifier")
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		if err := o.read(ctx, api, endpoint(o.path, scope, id), position{parent: id}, metrics); err != nil {
			return err
		}
	}
	return nil
}

type aggregation uint8

const (
	sum aggregation = iota
	maximum
	minimum
	average
)

type metricKey struct {
	name      string
	kind      string
	dimension string
	position
}

type statistic struct {
	value  float64
	count  int
	method aggregation
}

type metricSet struct {
	account string
	scope   scope
	product string
	detail  bool
	values  map[metricKey]statistic
}

func (m *metricSet) add(name, kind, dimension string, value float64, method aggregation, pos position) {
	m.record(metricKey{name: name, kind: kind, dimension: dimension}, value, method)
	if m.detail && pos != (position{}) {
		m.record(metricKey{name: name, kind: kind, dimension: dimension, position: pos}, value, method)
	}
}

func (m *metricSet) record(key metricKey, value float64, method aggregation) {
	stat := m.values[key]
	switch {
	case stat.count == 0:
		stat.value = value
	case method == maximum:
		stat.value = max(stat.value, value)
	case method == minimum:
		stat.value = min(stat.value, value)
	default:
		stat.value += value
	}
	stat.count++
	stat.method = method
	m.values[key] = stat
}

const (
	metricCapacityBytes = "capacity_bytes"
	metricQuota         = "quota"
	metricQuotaBytes    = "quota_bytes"
	metricQuotaCores    = "quota_cores"
	metricEnabled       = "enabled"
	metricConnections   = "connections"
	metricEvents        = "events"
)

var metricHelp = map[string]string{
	"resources":                            "Current number of resources.",
	"resources_by_state":                   "Current number of resources by reported state.",
	"usage_bytes":                          "Storage or memory usage in bytes.",
	metricCapacityBytes:                    "Allocated capacity in bytes.",
	"cpu_cores":                            "Allocated or measured CPU cores.",
	"replicas":                             "Number of workload replicas.",
	metricQuota:                            "Reported quota value in the units of the indicated resource.",
	"quota_unlimited":                      "Whether the provider reports this quota as unlimited.",
	metricQuotaBytes:                       "Reported quota in bytes.",
	metricQuotaCores:                       "Reported CPU quota in cores.",
	"traffic_bytes":                        "Traffic in bytes over the reporting window.",
	"requests":                             "Requests over the reporting window.",
	"viewers":                              "Reported viewers over the reporting window.",
	"watch_seconds":                        "Reported watch duration in seconds over the reporting window.",
	"duration_seconds":                     "Reported duration in seconds.",
	"certificate_expiry_timestamp_seconds": "Earliest reported certificate expiry as a Unix timestamp.",
	metricEnabled:                          "Number of resources with the indicated setting enabled.",
	"operations":                           "Reported operations over the reporting window.",
	metricConnections:                      "Reported database connections.",
	"queries_per_second":                   "Reported database queries per second.",
	metricEvents:                           "Reported events over the reporting window.",
	"tokens":                               "Reported token usage in the indicated series.",
	"objects":                              "Number of objects reported for the indicated resource.",
	"provider_value":                       "Reported value in the provider-defined units.",
	"ratio":                                "Reported ratio where one represents 100 percent.",
}

func (m *metricSet) emit(out chan<- prometheus.Metric) {
	for key, stat := range m.values {
		value := stat.value
		if stat.method == average {
			value /= float64(stat.count)
		}
		name := "arvancloud_" + m.product + "_" + key.name
		desc := prometheus.NewDesc(name, metricHelp[key.name],
			[]string{accountLabel, "region", "namespace", "kind", "dimension", "resource_id", "parent_id"}, nil)
		out <- prometheus.MustNewConstMetric(desc, prometheus.GaugeValue, value, m.account,
			m.scope.region, m.scope.namespace, key.kind, key.dimension, key.id, key.parent)
	}
}

func number(input any) (float64, bool) {
	var value float64
	var err error
	switch raw := input.(type) {
	case json.Number:
		value, err = raw.Float64()
	case string:
		value, err = strconv.ParseFloat(raw, 64)
	default:
		return 0, false
	}
	return value, err == nil && !math.IsNaN(value) && !math.IsInf(value, 0)
}

type field struct {
	path      string
	metric    string
	dimension string
	scale     float64
	method    aggregation
}

func (f field) add(metrics *metricSet, kind string, value any, pos position) bool {
	data := lookup(value, f.path)
	n, ok := number(data)
	if b, isBool := data.(bool); isBool {
		n, ok = boolValue(b), true
	}
	if ok {
		if f.scale != 0 {
			n *= f.scale
		}
		metrics.add(f.metric, kind, f.dimension, n, f.method, pos)
	}
	return ok
}

func boolValue(value bool) float64 {
	if value {
		return 1
	}
	return 0
}

func inventory(name string, kind scopeKind, source listSource, fields ...field) operation {
	return childInventory(name, kind, source, nil, fields...)
}

func childInventory(name string, kind scopeKind, source listSource, parent *listSource, fields ...field) operation {
	return operation{
		name: name, scope: kind, path: source.path, parent: parent, countChildren: parent != nil,
		read: func(ctx context.Context, api *apiScrape, target string, pos position, metrics *metricSet) error {
			rows, err := api.list(ctx, target, source)
			if err != nil {
				return err
			}
			inventoryMetrics(metrics, name, source, rows, fields, pos)
			return nil
		},
	}
}

func inventoryMetrics(metrics *metricSet, name string, source listSource, rows []object, fields []field, pos position) {
	// Parent-wide zeroes also describe successful empty child inventories.
	metrics.add("resources", name, "", 0, sum, position{})
	seen := make(map[string]bool)
	for _, row := range rows {
		pos.id = firstString(row, source.id)
		if pos.id != "" && seen[pos.id] {
			continue
		}
		seen[pos.id] = true
		metrics.add("resources", name, "", 1, sum, pos)
		if source.state != "" {
			state := normalizeState(firstString(row, source.state))
			metrics.add("resources_by_state", name, state, 1, sum, pos)
		}
		for _, field := range fields {
			field.add(metrics, name, row, pos)
		}
	}
}

func normalizeState(state string) string {
	state = strings.ReplaceAll(strings.ToLower(state), "-", "_")
	switch state {
	case "active", "available", "disabled", "inactive", "pending", "running", "succeeded",
		"failed", "error", "ready", "deleted", "deleting", "creating", "stopped", "stopping",
		"starting", "completed", "complete", "processing", metricEnabled, "queued", "queue",
		"build", "building", "paused", "shutoff", "in_use", "down", "up", "bound", "released",
		"push_ready", "creating_stream", "streaming", "stopping_stream", "verified", "unverified",
		"success", "warning", "normal", "resizing", "rebuilding", "backing_up", "accepted", "rejected":
		return state
	default:
		return "unknown"
	}
}

func jsonOperation(name string, kind scopeKind, path string, parent *listSource,
	parse func(any, position, *metricSet) error,
) operation {
	return operation{
		name: name, scope: kind, path: path, parent: parent,
		read: func(ctx context.Context, api *apiScrape, target string, pos position, metrics *metricSet) error {
			value, err := api.json(ctx, target)
			if err != nil {
				return err
			}
			return parse(value, pos, metrics)
		},
	}
}

func fieldsOperation(name, path string, parent *listSource, fields ...field) operation {
	return jsonOperation(name, accountScope, path, parent, func(value any, pos position, metrics *metricSet) error {
		present := false
		for _, field := range fields {
			present = field.add(metrics, name, value, pos) || present
		}
		if !present {
			return errors.New("API response is missing its measurement fields")
		}
		return nil
	})
}
