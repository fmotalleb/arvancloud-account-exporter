package main

import (
	"bytes"
	"context"
	"errors"
	"math"

	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
)

func paasPods(core string) operation {
	source := list(core+"pods", "items", "metadata.uid|metadata.name", "status.phase", kubernetes)
	return operation{
		name: "pods", scope: namespaceScope, path: source.path,
		read: func(ctx context.Context, api *apiScrape, target string, pos position, metrics *metricSet) error {
			pods, err := api.list(ctx, target, source)
			if err != nil {
				return err
			}
			inventoryMetrics(metrics, "pods", source, pods, nil, pos)
			metrics.add("resources", "ready_pods", "", 0, sum, pos)
			for _, pod := range pods {
				pos.id = firstString(pod, source.id)
				conditions, _ := lookup(pod, "status.conditions").([]any)
				for _, condition := range conditions {
					if firstString(condition, "type") == "Ready" {
						ready := firstString(condition, "status") == "True"
						metrics.add("resources", "ready_pods", "", boolValue(ready), sum, pos)
						break
					}
				}
			}
			return nil
		},
	}
}

func storageBucketMetrics(buckets *listSource) operation {
	return operation{
		name: "bucket_metrics", scope: accountScope, parent: buckets, path: storageAPI + "/buckets/{id}/metrics",
		read: func(ctx context.Context, api *apiScrape, endpoint string, pos position, metrics *metricSet) error {
			body, err := api.client.get(ctx, endpoint, api.auth)
			if err != nil {
				return err
			}
			return parseBucketMetrics(body, pos, metrics)
		},
	}
}

func parseBucketMetrics(body []byte, pos position, metrics *metricSet) error {
	parser := expfmt.NewTextParser(model.LegacyValidation)
	families, err := parser.TextToMetricFamilies(bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid bucket metric exposition")
	}
	family := families["storage_bucket_objects_total"]
	if family == nil || len(family.Metric) == 0 {
		return errors.New("bucket metrics lack the documented object gauge")
	}
	// Backend replicas can report the same bucket count.
	var count float64
	for _, sample := range family.Metric {
		if sample.Gauge == nil || sample.Gauge.Value == nil {
			return errors.New("invalid bucket object gauge")
		}
		value := sample.Gauge.GetValue()
		if value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
			return errors.New("invalid bucket object count")
		}
		// Reduce duplicate bucket readings once before rolling up all buckets.
		count = max(count, value)
	}
	metrics.add("objects", "bucket_metrics", "", count, sum, pos)
	return nil
}
