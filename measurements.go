package main

import (
	"context"
	"errors"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
)

func cdnTraffic(domain string, domains *listSource) operation {
	return fieldsOperation("delivery_1h", domain+"/reports/traffics?period=1h", domains,
		metric("data.statistics.traffics.total", "traffic_bytes", "total"),
		metric("data.statistics.traffics.hit", "traffic_bytes", "hit"),
		metric("data.statistics.traffics.miss", "traffic_bytes", "miss"),
		metric("data.statistics.traffics.bypass", "traffic_bytes", "bypass"),
		metric("data.statistics.requests.total", "requests", "total"))
}

func cdnStatus(domain string, domains *listSource) operation {
	return fieldsOperation("status_1h", domain+"/reports/status?period=1h", domains,
		metric("data.statistics.status_codes.2xx_sum", "requests", "2xx"),
		metric("data.statistics.status_codes.3xx_sum", "requests", "3xx"),
		metric("data.statistics.status_codes.4xx_sum", "requests", "4xx"),
		metric("data.statistics.status_codes.5xx_sum", "requests", "5xx"))
}

func cdnCertificates(value any, pos position, metrics *metricSet) error {
	source := items("", "id", "", unpaged)
	rows, err := source.rows(value)
	if err != nil {
		return err
	}
	inventoryMetrics(metrics, "certificates", source, rows, []field{
		metric("active", metricEnabled, "active"),
		metric("is_revoked", metricEnabled, "revoked"),
	}, pos)
	for _, row := range rows {
		if expiry, ok := certificateExpiry(firstString(row, "expiry_date")); ok {
			pos.id = firstString(row, "id")
			metrics.add("certificate_expiry_timestamp_seconds", "certificates", "", float64(expiry.Unix()), minimum, pos)
		}
	}
	return nil
}

func certificateExpiry(value string) (time.Time, bool) {
	for _, format := range []string{time.RFC3339, time.DateTime, time.DateOnly} {
		if expiry, err := time.Parse(format, value); err == nil {
			return expiry, true
		}
	}
	return time.Time{}, false
}

func cdnPlanUsage(domain string, domains *listSource) operation {
	return jsonOperation("plan_usage", accountScope, domain+"/plan/usages", domains, func(value any, pos position, metrics *metricSet) error {
		rows, ok := lookup(value, "data.feature_usages").([]any)
		if !ok {
			return errors.New("missing plan feature usage")
		}
		metrics.add("resources", "plan_features", "", float64(len(rows)), sum, pos)
		return nil
	})
}

func cdnAcceleration(domain string, domains *listSource) operation {
	return jsonOperation("acceleration", accountScope, domain+"/acceleration", domains, func(value any, pos position, metrics *metricSet) error {
		status := firstString(value, "data.status")
		if status == "" {
			return errors.New("missing acceleration status")
		}
		metrics.add("resources_by_state", "acceleration", normalizeState(status), 1, sum, pos)
		return nil
	})
}

func cdnCustomPages(domain string, domains *listSource) operation {
	return jsonOperation("custom_pages", accountScope, domain+"/custom-pages", domains, func(value any, pos position, metrics *metricSet) error {
		data, ok := lookup(value, "data").(object)
		if !ok {
			return errors.New("missing custom pages")
		}
		metrics.add("resources", "custom_pages", "", float64(len(data)), sum, pos)
		return nil
	})
}

func cdnRedirect(value any, pos position, metrics *metricSet) error {
	switch firstString(value, "data.f_redirect_to_www") {
	case "on", "true", "1", "www", metricEnabled:
		metrics.add("enabled", "www_redirect", "", 1, sum, pos)
	case "off", "false", "0", "disabled":
		metrics.add("enabled", "www_redirect", "", 0, sum, pos)
	default:
		return errors.New("unrecognized redirect setting")
	}
	return nil
}

func iaasQuota(value any, pos position, metrics *metricSet) error {
	if data, ok := lookup(value, "data").(object); ok {
		value = data
	}
	seen := false
	for _, item := range []struct {
		resource, limit, used, family string
		scale                         float64
	}{
		{"cores", "max_total_cores", "total_cores_used", metricQuotaCores, 1},
		{"ram", "max_total_ram_size", "total_ram_used", metricQuotaBytes, mib},
		{"servers", "max_total_instances", "total_instances_used", metricQuota, 1},
		{"floating_ips", "max_total_floating_ips", "total_floating_ips_used", metricQuota, 1},
		{"ssh_keys", "max_total_keypairs", "", metricQuota, 1},
		{"security_groups", "max_security_groups", "total_security_groups_used", metricQuota, 1},
		{"security_group_rules", "max_security_group_rules", "", metricQuota, 1},
		{"server_groups", "max_server_groups", "total_server_groups_used", metricQuota, 1},
		{"server_group_members", "max_server_group_members", "", metricQuota, 1},
	} {
		if n, ok := number(lookup(value, item.used)); ok {
			metrics.add(item.family, item.resource, "used", n*item.scale, sum, pos)
			seen = true
		}
		if unlimited, ok := lookup(value, item.limit+".unlimited").(bool); ok {
			metrics.add("quota_unlimited", item.resource, "", boolValue(unlimited), maximum, pos)
			seen = true
			if unlimited {
				continue
			}
		}
		if n, ok := number(lookup(value, item.limit+".value")); ok {
			metrics.add(item.family, item.resource, "limit", n*item.scale, sum, pos)
			seen = true
		}
	}
	if !seen {
		return errors.New("missing compute quotas")
	}
	return nil
}

func iaasSubnets(networks listSource) operation {
	return operation{
		name: "subnets", scope: regionScope, path: networks.path,
		read: func(ctx context.Context, api *apiScrape, target string, _ position, metrics *metricSet) error {
			rows, err := api.list(ctx, target, networks)
			if err != nil {
				return err
			}
			metrics.add("resources", "subnets", "", 0, sum, position{})
			source := items("", "id", "", unpaged)
			for _, network := range rows {
				if network["subnets"] == nil {
					continue
				}
				subnets, err := source.rows(network["subnets"])
				if err != nil {
					return err
				}
				inventoryMetrics(metrics, "subnets", source, subnets, nil, position{parent: firstString(network, networks.id)})
			}
			return nil
		},
	}
}

func iaasAdvertising() operation {
	return jsonOperation("ip_advertising", regionScope, iaasAPI+"/ip-advertising/status", nil, func(value any, pos position, metrics *metricSet) error {
		metrics.add("enabled", "ip_advertising", "", boolValue(firstString(value, "data.ip_range|ip_range") != ""), maximum, pos)
		return nil
	})
}

func iaasReport(servers *listSource) operation {
	return jsonOperation("server_usage", regionScope, iaasAPI+"/reports/{id}?period=1h", servers,
		func(value any, pos position, metrics *metricSet) error {
			return chartMetric(value, "data.charts.cpu.series|charts.cpu.series", "cpu_usage_1h", "provider_value", average, pos, metrics)
		})
}

func storageObjects(buckets *listSource) operation {
	source := items(storageAPI+"/buckets/{id}/objects", "", "", objectToken)
	return childInventory("objects", accountScope, source, buckets, metric("size", "usage_bytes", "listed_objects"))
}

func storageOperations() operation {
	return jsonOperation("storage_operations", accountScope, storageAPI+"/reports/operations", nil, func(value any, pos position, metrics *metricSet) error {
		rows, err := items("", "", "", unpaged).rows(value)
		if err != nil {
			return err
		}
		metrics.add("operations", "operations", "total", 0, sum, pos)
		metrics.add("operations", "operations", "successful", 0, sum, pos)
		for _, row := range rows {
			metric("totalOpsCount", "operations", "total").add(metrics, "operations", row, pos)
			metric("successfulOpsCount", "operations", "successful").add(metrics, "operations", row, pos)
		}
		return nil
	})
}

func paasStorage(core string) operation {
	return kubernetesQuantities("persistentvolumeclaims", core, []quantityField{
		{path: "spec.resources.requests", dimension: "requested"}, {path: "status.capacity", dimension: "capacity"},
	})
}

func paasQuotas(core string) operation {
	return kubernetesQuantities("resourcequotas", core, []quantityField{
		{path: "status.hard", dimension: "limit"}, {path: "status.used", dimension: "used"},
	})
}

type quantityField struct {
	path      string
	dimension string
}

func kubernetesQuantities(kind, core string, fields []quantityField) operation {
	source := list(core+kind, "items", "metadata.uid|metadata.name", "status.phase", kubernetes)
	return operation{
		name: kind, scope: namespaceScope, path: source.path,
		read: func(ctx context.Context, api *apiScrape, target string, pos position, metrics *metricSet) error {
			rows, err := api.list(ctx, target, source)
			if err != nil {
				return err
			}
			inventoryMetrics(metrics, kind, source, rows, nil, pos)
			for _, row := range rows {
				pos.id = firstString(row, source.id)
				for _, field := range fields {
					if err := addQuantities(row, field, pos, metrics); err != nil {
						return err
					}
				}
			}
			return nil
		},
	}
}

func addQuantities(row object, field quantityField, pos position, metrics *metricSet) error {
	values, _ := lookup(row, field.path).(object)
	for key, raw := range values {
		name := quantityMetric(key)
		if name == "" {
			continue
		}
		text, ok := raw.(string)
		if !ok {
			return errors.New("invalid Kubernetes resource quantity")
		}
		quantity, err := resource.ParseQuantity(text)
		if err != nil {
			return errors.New("invalid Kubernetes resource quantity")
		}
		// Quotas can overlap. Use the largest reported quota for summary samples.
		method := maximum
		if key == "storage" {
			method = sum
		}
		metrics.add(name, key, field.dimension, quantity.AsApproximateFloat64(), method, pos)
	}
	return nil
}

func quantityMetric(key string) string {
	switch key {
	case "cpu", "requests.cpu", "limits.cpu":
		return metricQuotaCores
	case "storage":
		return metricCapacityBytes
	case "memory", "requests.memory", "limits.memory", "requests.storage", "requests.ephemeral-storage", "limits.ephemeral-storage":
		return metricQuotaBytes
	case "pods", "services", "services.loadbalancers", "persistentvolumeclaims", "configmaps", "secrets", "replicationcontrollers":
		return metricQuota
	default:
		return ""
	}
}

func dbCluster(value any, pos position, metrics *metricSet) error {
	data, ok := lookup(value, "data").(object)
	if !ok {
		return errors.New("missing database cluster")
	}
	source := list("", "", "id", "status", unpaged)
	for _, key := range []string{"primaryInfo", "readOnlyNodesInfo", "standbyNodesInfo"} {
		var rows []object
		switch nodes := data[key].(type) {
		case object:
			rows = []object{nodes}
		case []any:
			var err error
			rows, err = source.rows(nodes)
			if err != nil {
				return err
			}
		}
		inventoryMetrics(metrics, key, source, rows, nil, pos)
	}
	return nil
}

func dbUsage(value any, pos position, metrics *metricSet) error {
	data, ok := lookup(value, "data.engine").(object)
	if !ok {
		return errors.New("missing database resource report")
	}
	for field, name := range map[string]string{metricConnections: metricConnections, "queryPerSeconds": "queries_per_second"} {
		if latest, ok := latestPoint(data[field]); ok {
			metrics.add(name, "engine", "", latest, sum, pos)
		}
	}
	return nil
}

func edgeRequests(value any, pos position, metrics *metricSet) error {
	return chartMetric(value, "data.series|series", "edge_1h", "requests", sum, pos, metrics)
}

func edgePlans() operation {
	return jsonOperation("plans", accountScope, edgeAPI+"/plans", nil, func(value any, pos position, metrics *metricSet) error {
		for _, path := range []string{"data.plans", "plans"} {
			if plans, ok := lookup(value, path).(object); ok {
				metrics.add("resources", "plans", "", float64(len(plans)), sum, pos)
				return nil
			}
		}
		return errors.New("missing Edge Computing plans")
	})
}

func namespaceInfo() operation {
	return jsonOperation("namespace", accountScope, edgeAPI+"/namespace", nil, func(value any, pos position, metrics *metricSet) error {
		if firstString(value, "data.namespace|namespace") == "" {
			return errors.New("missing Edge Computing namespace")
		}
		metrics.add("resources", "namespaces", "", 1, sum, pos)
		return nil
	})
}

func chartMetric(value any, paths, kind, name string, method aggregation, pos position, metrics *metricSet) error {
	for path := range strings.SplitSeq(paths, "|") {
		series, ok := lookup(value, path).([]any)
		if !ok {
			continue
		}
		if len(series) == 0 && method == sum {
			metrics.add(name, kind, "", 0, sum, pos)
		}
		for _, item := range series {
			points, _ := lookup(item, "data").([]any)
			for _, point := range points {
				if n, ok := number(point); ok {
					metrics.add(name, kind, "", n, method, pos)
				}
			}
		}
		return nil
	}
	return errors.New("missing chart series")
}

func latestPoint(value any) (float64, bool) {
	points, _ := value.([]any)
	for i := len(points) - 1; i >= 0; i-- {
		switch point := points[i].(type) {
		case []any:
			const pairLength = 2
			if len(point) == pairLength {
				if n, ok := number(point[1]); ok {
					return n, true
				}
			}
		case object:
			if n, ok := number(point["value"]); ok {
				return n, true
			}
		default:
			if n, ok := number(point); ok {
				return n, true
			}
		}
	}
	return 0, false
}
