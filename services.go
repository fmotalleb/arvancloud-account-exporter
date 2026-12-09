package main

func mediaCatalog() []collectorSection {
	channels := items(vodAPI+"/channels", "id", "status", numbered)
	adChannels := items(vadsAPI+"/channels", "id", "status", numbered)
	streams := items(liveAPI+"/streams", "id", "status", numbered)
	children := func(name, path string) operation {
		return childInventory(name, accountScope, items(vodAPI+"/channels/{id}/"+path, "id", "status", numbered), &channels)
	}
	return []collectorSection{
		section("vod.channels", true, inventory("channels", accountScope, channels)),
		section("vod.video", true, children("videos", "videos")),
		section("vod.audio", true, children("audios", "audios")),
		section("vod.audio_tracks", false, mediaChildren("audio_tracks", "audio-tracks", channels)),
		section("vod.subtitles", false, mediaChildren("subtitles", "subtitles", channels)),
		section("vod.files", true, children("files", "files")),
		section("vod.profiles", true, children("profiles", "profiles")),
		section("vod.tags", true, inventory("tags", accountScope, items(vodAPI+"/tags", "id|name", "", numbered))),
		section("vod.watermarks", true, children("watermarks", "watermarks")),
		section("vod.domain", false, mediaDomain(vodAPI)),
		section("vod.analytics", false, mediaAnalytics(vodAPI, "play-count", metricEvents), mediaAnalytics(vodAPI, "traffic", "traffic_bytes"),
			mediaAnalytics(vodAPI, "watch-time", "watch_seconds")),
		section("vod.reports", false, mediaReport(vodAPI)),
		section("vads.channels", true, inventory("channels", accountScope, adChannels)),
		section("vads.campaigns", true, childInventory("campaigns", accountScope,
			items(vadsAPI+"/channels/{id}/campaigns", "id", "status", numbered), &adChannels)),
		section("vads.ads", true, childInventory("ads", accountScope, items(vadsAPI+"/channels/{id}/ads", "id", "status", numbered), &adChannels)),
		section("vads.campaign_ads", false, campaignAds(adChannels)),
		section("vads.transactions", false, inventory("transactions", accountScope, items(vadsAPI+"/transactions", "id", "status", numbered))),
		section("vads.domain", false, mediaDomain(vadsAPI)),
		section("vads.reports", false, adReport(adChannels)),
		section("live.streams", true, inventory("streams", accountScope, streams, metric("archive_enabled", metricEnabled, "archive"))),
		section("live.watermarks", true, inventory("watermarks", accountScope, items(liveAPI+"/watermarks", "id", "", numbered))),
		section("live.domain", false, mediaDomain(liveAPI)),
		section("live.analytics", false, mediaAnalytics(liveAPI, "play-count", metricEvents), mediaAnalytics(liveAPI, "traffic", "traffic_bytes"),
			mediaAnalytics(liveAPI, "watch-time", "watch_seconds")),
		section("live.reports", false, mediaReport(liveAPI)),
		section("live.metrics", true, liveStats(&streams)),
	}
}

func serviceCatalog() []collectorSection {
	db := items(dbAPI+"/instances", "id", "status", camelNumbered)
	ai := items(aiAPI+"/endpoints", "id", "status", unpaged)
	edge := items(edgeAPI+"/edge-computes", "id", "status", numbered)
	return []collectorSection{
		section("aiaas.buckets", true, inventory("buckets", regionScope, items(aiAPI+"/buckets/{region}", "id|name", "", unpaged))),
		section("aiaas.datasets", true, inventory("datasets", accountScope, items(aiAPI+"/datasets", "id", "", unpaged))),
		section("aiaas.data_sources", true, inventory("data_sources", accountScope, items(aiAPI+"/datasources", "id", "file.status", unpaged))),
		section("aiaas.endpoints", true, inventory("endpoints", accountScope, ai)),
		section("aiaas.metrics", true, aiTokens(&ai)),
		section("aiaas.guardrails", true, inventory("guardrail_rules", accountScope, items(aiAPI+"/guardrail-rules", "id", "", unpaged))),
		section("aiaas.knowledge_bases", true, inventory("knowledge_bases", accountScope, items(aiAPI+"/knowledge-bases", "id", "status", unpaged))),
		section("aiaas.models", false, inventory("models", accountScope, items(aiAPI+"/models", "id", "", unpaged), metric("disabled", metricEnabled, "disabled")),
			inventory("providers", accountScope, items(aiAPI+"/providers", "id|name", "", unpaged))),
		section("dbaas.datacenters", true, inventory("datacenters", accountScope, items(dbAPI+"/datacenters", "id", "", unpaged),
			metric("disabled", metricEnabled, "disabled"))),
		section("dbaas.instances", true, inventory("instances", accountScope, db,
			metric("flavor.cpu", "cpu_cores", ""), capacity("flavor.ramSizeGigaBytes", "ram", gib),
			capacity("flavor.diskSizeGigaBytes", "disk", gib))),
		section("dbaas.clusters", true, jsonOperation("cluster_nodes", accountScope, dbAPI+"/instances/{id}/clusters", &db, dbCluster)),
		section("dbaas.backups", true, childInventory("backups", accountScope,
			items(dbAPI+"/instances/{id}/backups", "id", "status", unpaged), &db)),
		section("dbaas.resources", false, jsonOperation("resource_usage", accountScope, dbAPI+"/instances/{id}/resources", &db, dbUsage)),
		section("ec.functions", true, inventory("functions", accountScope, edge, metric("is_managed", metricEnabled, "managed"))),
		section("ec.routes", true, childInventory("routes", accountScope, items(edgeAPI+"/edge-computes/{id}/routes", "id", "status", numbered), &edge)),
		section("ec.deployments", true, childInventory("deployments", accountScope,
			items(edgeAPI+"/edge-computes/{id}/deployments", "id", "", numbered), &edge)),
		section("ec.reports", true, jsonOperation("requests_1h", accountScope, edgeAPI+"/reports/requests?period=1h", nil, edgeRequests)),
		section("ec.namespace", false, namespaceInfo()),
		section("ec.plans", false, edgePlans()),
		section("ec.applications", false, inventory("applications", accountScope, items(edgeAPI+"/applications", "id|key", "", unpaged))),
		section("ec.templates", false, inventory("templates", accountScope, items(edgeAPI+"/templates", "id|key", "", unpaged))),
	}
}
