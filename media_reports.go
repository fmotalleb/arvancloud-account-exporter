package main

import (
	"context"
	"errors"
	"net/url"
	"time"
)

func mediaChildren(name, path string, channels listSource) operation {
	return nestedInventory(name, channels, "/videos", vodAPI+"/videos/{id}/"+path)
}

func campaignAds(channels listSource) operation {
	return nestedInventory("campaign_ads", channels, "/campaigns", vadsAPI+"/campaigns/{id}/ads")
}

func nestedInventory(name string, parent listSource, intermediate, target string) operation {
	middle := items(parent.path+"/{id}"+intermediate, "id", "", numbered)
	source := items(target, "id", "status", numbered)
	return operation{
		name: name, scope: accountScope, path: middle.path, parent: &parent,
		read: func(ctx context.Context, api *apiScrape, endpointURL string, _ position, metrics *metricSet) error {
			rows, err := api.list(ctx, endpointURL, middle)
			if err != nil {
				return err
			}
			metrics.add("resources", name, "", 0, sum, position{})
			seen := make(map[string]bool)
			for _, row := range rows {
				id := firstString(row, middle.id)
				if id == "" || id == "." || id == ".." {
					return errors.New("missing or invalid inventory identifier")
				}
				if seen[id] {
					continue
				}
				seen[id] = true
				children, err := api.list(ctx, endpoint(source.path, scope{}, id), source)
				if err != nil {
					return err
				}
				inventoryMetrics(metrics, name, source, children, nil, position{parent: id})
			}
			return nil
		},
	}
}

func mediaDomain(base string) operation {
	return jsonOperation("domain", accountScope, base+"/domain", nil, func(value any, pos position, metrics *metricSet) error {
		if lookup(value, "data") == nil {
			return errors.New("missing media domain response")
		}
		if firstString(value, "data.domain|data.name") != "" {
			metrics.add("resources", "domains", "", 1, sum, pos)
			return nil
		}
		switch data := lookup(value, "data").(type) {
		case string:
			metrics.add("resources", "domains", "", boolValue(data != ""), sum, pos)
		case []any:
			metrics.add("resources", "domains", "", float64(len(data)), sum, pos)
		default:
			return errors.New("unrecognized media domain response")
		}
		return nil
	})
}

func mediaReport(base string) operation {
	return fieldsOperation("domain_statistics", base+"/report/statistics", nil,
		metric("data.video_count", "resources", "videos"), metric("data.channel_count", "resources", "channels"),
		metric("data.videos_count", "resources", "videos"), metric("data.channels_count", "resources", "channels"))
}

func mediaAnalytics(base, endpointName, metricName string) operation {
	kind := endpointName + "_1h"
	return jsonOperation(kind, accountScope, base+"/analytics/"+endpointName+"?period=1h&interval=hourly&aggregate=SUM", nil,
		func(value any, pos position, metrics *metricSet) error {
			for _, path := range []string{"data.total", "data.value", "data"} {
				if n, ok := number(lookup(value, path)); ok {
					metrics.add(metricName, kind, "", n, sum, pos)
					return nil
				}
			}
			return chartMetric(value, "data.series|data.charts.series|series", kind, metricName, sum, pos, metrics)
		})
}

func liveStats(streams *listSource) operation {
	const kind = "stream_1h"
	path := liveAPI + "/streams/{id}/metrics/stats"
	fields := []field{
		metric("data.total_unique_viewers", "viewers", "unique_per_stream"),
		{path: "data.max_concurrent_viewers", metric: "viewers", dimension: "peak", method: maximum},
		{path: "data.avg_startup_time_ms", metric: "duration_seconds", dimension: "startup_mean", scale: milliseconds, method: average},
		{path: "data.avg_rebuffer_count", metric: metricEvents, dimension: "rebuffer_mean", method: average},
		{path: "data.avg_abr_switches", metric: metricEvents, dimension: "abr_switch_mean", method: average},
	}

	op := fieldsOperation(kind, path, streams, fields...)
	read := op.read
	op.read = func(ctx context.Context, api *apiScrape, target string, pos position, metrics *metricSet) error {
		query := timeRange(api.now, "start_time", "end_time", time.RFC3339)
		return read(ctx, api, target+"?"+query.Encode(), pos, metrics)
	}
	return op
}

func timeRange(now time.Time, start, end, layout string) url.Values {
	return url.Values{start: {now.Add(-time.Hour).Format(layout)}, end: {now.Format(layout)}}
}

func adReport(channels listSource) operation {
	const kind = "ad_tracking_1h"
	path := vadsAPI + "/channels/{id}/ads"
	return operation{
		name: kind, scope: accountScope, path: path, parent: &channels,
		read: func(ctx context.Context, api *apiScrape, target string, _ position, metrics *metricSet) error {
			ads, err := api.list(ctx, target, items(path, "id", "", numbered))
			if err != nil {
				return err
			}
			query := timeRange(api.now, "from", "to", time.DateTime)
			for _, ad := range ads {
				id := firstString(ad, "id")
				if id == "" || id == "." || id == ".." {
					return errors.New("missing or invalid ad identifier")
				}
				for _, event := range []string{"impression", "click", "complete"} {
					report := endpoint(vadsAPI+"/ads/{id}/reports/track/"+event+"/hourly", scope{}, id)
					value, err := api.json(ctx, report+"?"+query.Encode())
					if err != nil {
						return err
					}
					if err := adEvents(value, event, position{id: id}, metrics); err != nil {
						return err
					}
				}
			}
			return nil
		},
	}
}

func adEvents(value any, event string, pos position, metrics *metricSet) error {
	for _, path := range []string{"data.total", "data.count", "data"} {
		if n, ok := number(lookup(value, path)); ok {
			metrics.add(metricEvents, "ad_tracking_1h", event, n, sum, pos)
			return nil
		}
	}
	return chartMetric(value, "data.series|series", "ad_tracking_1h_"+event, metricEvents, sum, pos, metrics)
}

func aiTokens(endpoints *listSource) operation {
	return operation{
		name: "endpoint_tokens", scope: accountScope, path: endpoints.path,
		read: func(ctx context.Context, api *apiScrape, target string, pos position, metrics *metricSet) error {
			rows, err := api.list(ctx, target, *endpoints)
			if err != nil {
				return err
			}
			for _, endpoint := range rows {
				pos.id = firstString(endpoint, endpoints.id)
				if pos.id == "" {
					return errors.New("missing AI endpoint identifier")
				}
				if err := endpointTokens(endpoint, metrics, pos); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

func endpointTokens(endpoint object, metrics *metricSet, pos position) error {
	rows, ok := endpoint["metrics"].([]any)
	if !ok && endpoint["metrics"] != nil {
		return errors.New("invalid AI endpoint metrics")
	}
	for _, row := range rows {
		dimension := ""
		switch firstString(row, "name") {
		case "consumedInTokensTotal":
			dimension = "input"
		case "consumedOutTokensTotal":
			dimension = "output"
		default:
			continue
		}
		value, ok := number(lookup(row, "value"))
		if !ok {
			return errors.New("invalid AI token usage")
		}
		metrics.add("tokens", "endpoint_tokens", dimension, value, sum, pos)
	}
	return nil
}
