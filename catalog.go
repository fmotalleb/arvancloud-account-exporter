package main

const (
	apiRoot    = "https://napi.arvancloud.ir"
	cdnAPI     = apiRoot + "/cdn/4.0"
	iaasAPI    = apiRoot + "/ecc/v1/regions/{region}"
	iaasV3     = "https://ecc.{region}.arvanapis.ir/v3"
	storageAPI = "https://storage.arvanapis.ir/v1"
	paasAPI    = apiRoot + "/caas/v2/zones/{region}"
	vodAPI     = apiRoot + "/vod/2.0"
	liveAPI    = apiRoot + "/live/2.0"
	vadsAPI    = apiRoot + "/vads/2.0"
	aiAPI      = apiRoot + "/ai/v1"
	dbAPI      = apiRoot + "/dbaas/v2"
	edgeAPI    = apiRoot + "/ec/v1"
)

const (
	mib          = 1 << 20
	gib          = 1 << 30
	milliseconds = 0.001
)

func catalog() []collectorSection {
	return appendSections(
		[]collectorSection{section(walletCollector, false)},
		cdnCatalog(), iaasCatalog(), storageCatalog(), paasCatalog(), mediaCatalog(), serviceCatalog(),
	)
}

func appendSections(groups ...[]collectorSection) []collectorSection {
	var sections []collectorSection
	for _, group := range groups {
		sections = append(sections, group...)
	}
	return sections
}

func section(name string, enabledWithGroup bool, operations ...operation) collectorSection {
	return collectorSection{name: name, enabledWithGroup: enabledWithGroup, operations: operations}
}

func list(path, items, id, state string, mode pagination) listSource {
	return listSource{path: path, items: items, id: id, state: state, pagination: mode}
}

func items(path, id, state string, mode pagination) listSource {
	return list(path, "data|", id, state, mode)
}

func metric(path, name, dimension string) field {
	return field{path: path, metric: name, dimension: dimension}
}

func capacity(path, dimension string, scale float64) field {
	return field{path: path, metric: metricCapacityBytes, dimension: dimension, scale: scale}
}

func cdnCatalog() []collectorSection {
	domains := items(cdnAPI+"/domains", "domain|name", "status", numbered)
	domain := cdnAPI + "/domains/{id}"
	children := func(name, path, state string, mode pagination, fields ...field) operation {
		return childInventory(name, accountScope, items(domain+path, "id|name", state, mode), &domains, fields...)
	}
	return []collectorSection{
		section("cdn.domains", true, inventory("domains", accountScope, domains),
			inventory("domain_transfers", accountScope, items(cdnAPI+"/domains/transfer", "id|domain", "status", numbered)),
			inventory("domain_claims", accountScope, items(cdnAPI+"/domains/claims", "id", "status", numbered))),
		section("cdn.dns", true, children("dns_records", "/dns-records", "", numbered)),
		section("cdn.secondary_dns", false, fieldsOperation("secondary_dns", domain+"/secondary-dns", &domains,
			metric("data.status", metricEnabled, ""))),
		section("cdn.plans", false, cdnPlanUsage(domain, &domains)),
		section("cdn.caching", true, fieldsOperation("cache", domain+"/caching", &domains,
			metric("data.cache_developer_mode", metricEnabled, "developer_mode"),
			metric("data.cache_consistent_uptime", metricEnabled, "consistent_uptime"))),
		section("cdn.load_balancing", true, children("load_balancers", "/load-balancers", "status", numbered)),
		section("cdn.page_rules", true, children("page_rules", "/page-rules", "", numbered)),
		section("cdn.host_header_whitelist", false, fieldsOperation("host_header_whitelist", domain+"/host-header-whitelists", &domains,
			metric("data.globally_whitelisted", metricEnabled, "global"))),
		section("cdn.acceleration", false, cdnAcceleration(domain, &domains)),
		section("cdn.custom_pages", false, cdnCustomPages(domain, &domains)),
		section("cdn.redirects", false, jsonOperation("www_redirect", accountScope, domain+"/settings/www-redirect", &domains, cdnRedirect)),
		section("cdn.log_forwarders", true, children("log_forwarders", "/log-forwarders", "status", numbered)),
		section("cdn.metric_exporters", true, inventory("metric_exporters", accountScope,
			items(cdnAPI+"/metric-exporters", "id", "", numbered), metric("status", metricEnabled, ""))),
		section("cdn.transport_proxy", true, children("transport_proxies", "/transport-layer-proxies", "status", numbered)),
		section("cdn.response_transforms", true, children("response_transforms", "/response-transforms", "", numbered)),
		section("cdn.troubleshooting", false, children("troubleshoots", "/troubleshoots", "status", numbered)),
		section("cdn.reports", true, cdnTraffic(domain, &domains),
			fieldsOperation("visitors_1h", domain+"/reports/visitors?period=1h", &domains,
				metric("data.statistics.visitors.total_visitors", "viewers", "")),
			fieldsOperation("dns_requests_1h", domain+"/reports/dns-requests?period=1h", &domains,
				metric("data.statistics.total", "requests", "")), cdnStatus(domain, &domains)),
		section("cdn.attack_reports", false, fieldsOperation("attacks_1h", domain+"/reports/attacks?period=1h", &domains,
			metric("data.statistics.Attacks.total_attacks", metricEvents, ""))),
		section("cdn.aggregated_reports", false, inventory("aggregated_report_1h", accountScope,
			items(cdnAPI+"/reports/aggregated/details?period=1h", "", "", numbered),
			metric("total_downstream", "traffic_bytes", "downstream"), metric("total_upstream", "traffic_bytes", "upstream"),
			metric("total_requests", "requests", ""))),
		section("cdn.security.firewall", true, children("firewall_rules", "/firewall/rules", "", numbered)),
		section("cdn.security.waf", true, children("waf_rules", "/waf/rules", "", numbered),
			fieldsOperation("waf", domain+"/waf/settings", &domains, metric("data.is_enabled", metricEnabled, ""))),
		section("cdn.security.ddos", true, children("ddos_rules", "/ddos/rules", "", numbered, metric("is_enabled", metricEnabled, "")),
			fieldsOperation("ddos", domain+"/ddos/settings", &domains, metric("data.is_enabled", metricEnabled, ""))),
		section("cdn.security.rate_limiting", true, children("rate_limit_rules", "/rate-limit/rules", "", numbered)),
		section("cdn.security.account_firewall", true, inventory("account_firewall_rules", accountScope,
			items(cdnAPI+"/account/firewall-rules", "id", "", numbered))),
		section("cdn.apps", true, children("apps", "/apps", "status", numbered)),
		section("cdn.tls", true, jsonOperation("certificates", accountScope, domain+"/ssl/certificates", &domains, cdnCertificates),
			children("certificate_orders", "/ssl/orders", "status", unpaged)),
		section("cdn.health_checks", true, children("health_checks", "/health-checks", "status", unpaged, metric("is_enabled", metricEnabled, ""))),
		section("cdn.lists", true, inventory("dynamic_lists", accountScope, items(cdnAPI+"/dynamic-fields?scope=private", "id", "", numbered))),
	}
}

func iaasCatalog() []collectorSection {
	servers := items(iaasV3+"/servers", "id", "state", camelNumbered)
	legacyServers := list(iaasAPI+"/servers", "data.servers|servers|data|", "id", "status", unpaged)
	schedules := items(iaasV3+"/backup-schedules", "id", "", camelNumbered)
	networks := list(iaasAPI+"/networks", "data.networks|networks|data|", "id", "status", unpaged)
	regional := func(name, path, state string, fields ...field) operation {
		return inventory(name, regionScope, list(iaasAPI+path, "data."+name+"|"+name+"|data|", "id|name", state, unpaged), fields...)
	}
	return []collectorSection{
		section("iaas.servers", true, inventory("legacy_servers", regionScope, legacyServers,
			metric("flavor.vcpus", "cpu_cores", ""), capacity("flavor.ram", "ram", mib), capacity("flavor.disk", "disk", gib)),
			inventory("servers", iaasV3Scope, servers,
				metric("flavor.cpuCores", "cpu_cores", ""), capacity("flavor.ramMegaBytes", "ram", mib),
				capacity("flavor.rootDiskGigaBytes", "disk", gib), metric("backupEnabled", metricEnabled, "backup"))),
		section("iaas.availability_zones", true, inventory("availability_zones", iaasV3Scope,
			items(iaasV3+"/availability-zones", "code|zone", "state", unpaged))),
		section("iaas.dedicated_servers", true, regional("dedicated_servers", "/dedicated-servers/servers", "status",
			metric("vcpus", "cpu_cores", "allocated"), metric("vcpus_used", "cpu_cores", "used"))),
		section("iaas.databases", false, regional("database_flavors", "/databases/flavors", "")),
		section("iaas.floating_ips", true, regional("floating_ips", "/float-ips/ips", "status")),
		section("iaas.images", true, inventory("images", iaasV3Scope, items(iaasV3+"/images", "id", "status", camelNumbered))),
		section("iaas.ip_advertising", false, iaasAdvertising()),
		section("iaas.networks", true, inventory("networks", regionScope, networks, metric("admin_state_up", metricEnabled, ""))),
		section("iaas.ports", true, regional("ports", "/ports", "status")),
		section("iaas.quota", true, jsonOperation("compute", regionScope, iaasAPI+"/quota", nil, iaasQuota)),
		section("iaas.reports", false, iaasReport(&legacyServers)),
		section("iaas.security_groups", true, regional("security_groups", "/securities", "")),
		section("iaas.firewalls", true, inventory("firewalls", iaasV3Scope, items(iaasV3+"/firewalls", "id", "state", camelNumbered))),
		section("iaas.server_groups", true, inventory("server_groups", iaasV3Scope, items(iaasV3+"/server-groups", "id", "", camelNumbered))),
		section("iaas.plans", false, inventory("flavors", iaasV3Scope, items(iaasV3+"/flavors", "id", "", camelNumbered))),
		section("iaas.snapshots", true, regional("snapshots", "/snapshots", "status", capacity("size", "", gib))),
		section("iaas.ssh_keys", true, inventory("ssh_keys", iaasV3Scope, items(iaasV3+"/ssh-keys", "name|id", "", camelNumbered))),
		section("iaas.subnets", true, iaasSubnets(networks)),
		section("iaas.tags", true, regional("tags", "/tags", "")),
		section("iaas.traffic_packages", false, regional("traffic_packages", "/traffic-packages/list", "")),
		section("iaas.volumes", true, regional("volumes", "/volumes", "status", capacity("size", "", gib))),
		section("iaas.backups", true, inventory("backup_schedules", iaasV3Scope, schedules),
			childInventory("backups", iaasV3Scope, items(iaasV3+"/backup-schedules/{id}/backups", "id", "status", camelNumbered), &schedules,
				metric("sizeBytes", metricCapacityBytes, ""))),
	}
}

func storageCatalog() []collectorSection {
	buckets := items(storageAPI+"/buckets", "name", "multiZoneStatus", unpaged)
	antivirus := items(storageAPI+"/av", "id", "", camelNumbered)
	bucket := storageAPI + "/buckets/{id}"
	return []collectorSection{
		section("storage.buckets", true, inventory("buckets", accountScope, buckets,
			metric("isShared", metricEnabled, "shared"), metric("isDeleting", metricEnabled, "deleting"))),
		section("storage.access_points", true, inventory("access_points", accountScope, items(storageAPI+"/access-points", "id", "", camelNumbered))),
		section("storage.antivirus", true, inventory("antivirus_configs", accountScope, antivirus, metric("enabled", metricEnabled, "")),
			fieldsOperation("antivirus_scans", storageAPI+"/av/{id}/scans-summary", &antivirus,
				metric("data.safeObjectsCount", "objects", "safe"), metric("data.unsafeObjectsCount", "objects", "unsafe"),
				metric("data.objectsNeedScanCount", "objects", "pending"), metric("data.objectsInScanCount", "objects", "scanning"))),
		section("storage.acceleration", false, fieldsOperation("bucket_acceleration", bucket+"/acceleration", &buckets,
			metric("data.isActive", metricEnabled, ""))),
		section("storage.bucket_downloads", true, inventory("bucket_downloads", accountScope, items(storageAPI+"/bucket-downloads", "id", "", camelNumbered))),
		section("storage.custom_domains", true, childInventory("custom_domains", accountScope, items(bucket+"/custom-domains", "id", "", camelNumbered), &buckets)),
		section("storage.reports", true, fieldsOperation("storage", storageAPI+"/reports/storage", nil,
			metric("data.storageBytes", "usage_bytes", ""), metric("data.objectsCount", "objects", ""),
			metric("data.maxBucketsCount", metricQuota, "buckets")),
			fieldsOperation("traffic", storageAPI+"/reports/traffic", nil,
				metric("data.uploadBytes", "traffic_bytes", "upload"), metric("data.bypassTrafficBytes", "traffic_bytes", "bypass"),
				metric("data.cachedTrafficBytes", "traffic_bytes", "cached")),
			storageOperations()),
		section("storage.replication", true, inventory("replications", accountScope, items(storageAPI+"/replications", "id", "status", camelNumbered),
			metric("isEnabled", metricEnabled, ""))),
		section("storage.objects", false, storageObjects(&buckets)),
		section("storage.bucket_metrics", false, storageBucketMetrics(&buckets)),
		section("storage.migrations", true, inventory("migrations", accountScope, items(storageAPI+"/migrations", "id", "status", camelNumbered),
			metric("stats.transferredBytes", "usage_bytes", "transferred"), metric("stats.failedFiles", "objects", "failed"))),
	}
}

func paasCatalog() []collectorSection {
	core := paasAPI + "/api/v1/namespaces/{namespace}/"
	api := paasAPI + "/apis/"
	nsList := func(group, name string, fields ...field) operation {
		path := core
		if group != "" {
			path = api + group + "/namespaces/{namespace}/"
		}
		return inventory(name, namespaceScope, list(path+name, "items", "metadata.uid|metadata.name", "", kubernetes), fields...)
	}
	return []collectorSection{
		section("paas.workloads", true, paasPods(core),
			nsList("apps/v1", "deployments", metric("spec.replicas", "replicas", "desired"), metric("status.readyReplicas", "replicas", "ready")),
			nsList("apps/v1", "replicasets", metric("status.readyReplicas", "replicas", "ready")),
			nsList("apps/v1", "statefulsets", metric("status.readyReplicas", "replicas", "ready")),
			nsList("apps/v1", "controllerrevisions"), nsList("", "replicationcontrollers", metric("status.readyReplicas", "replicas", "ready"))),
		section("paas.autoscaling", true, nsList("autoscaling/v2", "horizontalpodautoscalers",
			metric("status.currentReplicas", "replicas", "current"), metric("status.desiredReplicas", "replicas", "desired"))),
		section("paas.batch", true, nsList("batch/v1", "jobs", metric("status.active", "replicas", "active"),
			metric("status.failed", "replicas", "failed"), metric("status.succeeded", "replicas", "succeeded")),
			nsList("batch/v1", "cronjobs", metric("spec.suspend", metricEnabled, "suspended"))),
		section("paas.networking", true, nsList("", "services"), nsList("", "endpoints"),
			nsList("discovery.k8s.io/v1", "endpointslices"), nsList("networking.k8s.io/v1", "ingresses")),
		section("paas.storage", true, paasStorage(core)),
		section("paas.config", false, nsList("", "configmaps")),
		section("paas.quotas", true, paasQuotas(core), nsList("", "limitranges")),
		section("paas.coordination", true, nsList("coordination.k8s.io/v1", "leases")),
		section("paas.events", false, nsList("events.k8s.io/v1", "events")),
		section("paas.rbac", true, nsList("rbac.authorization.k8s.io/v1", "roles"),
			nsList("rbac.authorization.k8s.io/v1", "rolebindings"), nsList("", "serviceaccounts")),
	}
}
