package server

// Live Service Dependency Topology Map: builds a real-time graph of SLD's edge
// router, DNS, shared infrastructure/plugins, project apps, workers, dedicated
// databases/caches, cross-project HTTP dependencies from .env, and live
// service-to-service edges observed in OpenTelemetry traces.

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strings"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

// TopologyNode is one vertex in the live service dependency graph.
type TopologyNode struct {
	ID          string  `json:"id"`
	Kind        string  `json:"kind"` // edge | app | worker | database | cache | mail | storage | plugin
	Layer       int     `json:"layer"` // 0=edge, 1=apps/workers, 2=data/infra
	Label       string  `json:"label"`
	Subtitle    string  `json:"subtitle,omitempty"`
	ProjectID   string  `json:"project_id,omitempty"`
	ProjectName string  `json:"project_name,omitempty"`
	Status      string  `json:"status"` // running | stopped | partial
	Runtime     string  `json:"runtime,omitempty"`
	Domain      string  `json:"domain,omitempty"`
	URL         string  `json:"url,omitempty"`
	TLS         bool    `json:"tls,omitempty"`
	DebugMode   string  `json:"debug_mode,omitempty"`
	Chaos       bool    `json:"chaos,omitempty"`
	Container   string  `json:"container,omitempty"`
	CPUPercent  float64 `json:"cpu_percent,omitempty"`
	MemMB       float64 `json:"mem_mb,omitempty"`
}

// TopologyEdge is a directed dependency between two TopologyNodes.
type TopologyEdge struct {
	ID       string `json:"id"`
	Source   string `json:"source"`
	Target   string `json:"target"`
	Label    string `json:"label,omitempty"`
	Kind     string `json:"kind"` // http | db | cache | mail | storage | service | otel
	Animated bool   `json:"animated,omitempty"`
}

type topologySummary struct {
	TotalNodes     int `json:"total_nodes"`
	RunningNodes   int `json:"running_nodes"`
	TotalEdges     int `json:"total_edges"`
	Projects       int `json:"projects"`
	SharedServices int `json:"shared_services"`
	OtelEdges      int `json:"otel_edges"`
}

type topologyResponse struct {
	Nodes   []TopologyNode  `json:"nodes"`
	Edges   []TopologyEdge  `json:"edges"`
	Summary topologySummary `json:"summary"`
}

func (s *Server) registerTopology(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/topology", s.handleTopology)
}

func (s *Server) handleTopology(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.buildTopology(r.Context()))
}

func (s *Server) buildTopology(ctx context.Context) topologyResponse {
	nodesMap := map[string]*TopologyNode{}
	edgesMap := map[string]TopologyEdge{}
	addNode := func(n TopologyNode) {
		if _, exists := nodesMap[n.ID]; !exists {
			cp := n
			nodesMap[n.ID] = &cp
		}
	}
	addEdge := func(e TopologyEdge) {
		if e.Source == "" || e.Target == "" || e.Source == e.Target {
			return
		}
		if e.ID == "" {
			e.ID = e.Source + "->" + e.Target + ":" + e.Kind
		}
		if _, exists := edgesMap[e.ID]; !exists {
			edgesMap[e.ID] = e
		}
	}

	allContainers, _ := s.opts.Engine.ListAllContainers(ctx)
	byName := map[string]*reconcile.ActualContainer{}
	byProject := map[string][]*reconcile.ActualContainer{}
	for _, c := range allContainers {
		byName[c.Name] = c
		if pid := c.Labels[docker.LabelProject]; pid != "" {
			byProject[pid] = append(byProject[pid], c)
		}
	}

	containerStatus := func(names ...string) (string, string) {
		for _, n := range names {
			if c, ok := byName[n]; ok {
				return c.State, c.Name
			}
		}
		return "stopped", ""
	}

	// 1. Edge infrastructure nodes: Router & DNS.
	routerState, routerName := containerStatus("sld-router")
	addNode(TopologyNode{
		ID:        "infra:router",
		Kind:      "edge",
		Layer:     0,
		Label:     "SLD Router (Traefik)",
		Subtitle:  fmt.Sprintf("HTTP/HTTPS ingress (.%s)", config.DefaultTLD()),
		Status:    routerState,
		Container: routerName,
	})
	dnsState, dnsName := containerStatus("sld-dns")
	addNode(TopologyNode{
		ID:        "infra:dns",
		Kind:      "edge",
		Layer:     0,
		Label:     "SLD DNS (CoreDNS)",
		Subtitle:  "*." + config.DefaultTLD(),
		Status:    dnsState,
		Container: dnsName,
	})
	addEdge(TopologyEdge{
		Source:   "infra:dns",
		Target:   "infra:router",
		Label:    "*." + config.DefaultTLD(),
		Kind:     "http",
		Animated: dnsState == "running" && routerState == "running",
	})

	// 2. Shared infrastructure & plugin containers.
	sharedServicesCount := 0
	sharedByKind := map[string]string{} // "redis" | "mail" | "storage" | "mysql" | "postgres" -> nodeID
	for _, c := range allContainers {
		if c.Labels[docker.LabelProject] != "" {
			continue
		}
		name := strings.ToLower(c.Name)
		img := strings.ToLower(c.Image)
		if name == "sld-router" || name == "sld-dns" || strings.HasSuffix(name, "-app-1") || name == "sld-app-1" {
			continue
		}
		kind := ""
		shortKind := ""
		switch {
		case isRedisImage(img) || strings.Contains(name, "redis"):
			kind = "cache"
			shortKind = "redis"
		case strings.Contains(img, "mailpit") || strings.Contains(name, "mailpit"):
			kind = "mail"
			shortKind = "mail"
		case strings.Contains(img, "minio") || strings.Contains(name, "minio"):
			kind = "storage"
			shortKind = "storage"
		case dbEngine(img) != "":
			kind = "database"
			shortKind = dbEngine(img)
		case strings.HasPrefix(name, "sld-plugin-") || c.Labels[pluginLabel] != "":
			kind = "plugin"
			shortKind = c.Labels[pluginLabel]
		}
		if kind == "" {
			continue
		}
		nid := "shared:" + c.Name
		addNode(TopologyNode{
			ID:        nid,
			Kind:      kind,
			Layer:     2,
			Label:     c.Name,
			Subtitle:  c.Image,
			Status:    c.State,
			Container: c.Name,
		})
		sharedServicesCount++
		if shortKind != "" && sharedByKind[shortKind] == "" {
			sharedByKind[shortKind] = nid
		}
	}

	// Snapshot active chaos rules & usage cache (non-blocking).
	activeChaos := map[string]bool{}
	if s.chaos != nil {
		s.chaos.mu.Lock()
		for pid := range s.chaos.rules {
			activeChaos[pid] = true
		}
		s.chaos.mu.Unlock()
	}
	usageByID := map[string]docker.Usage{}
	if s.usage != nil {
		s.usage.mu.Lock()
		for cid, u := range s.usage.byID {
			usageByID[cid] = u
		}
		s.usage.mu.Unlock()
	}

	// 3. Scan projects, apps, workers, and private services.
	scanned, _ := s.scan(false)
	domainToNode := map[string]string{}
	serviceNameToNode := map[string]string{}
	projectEnvByID := map[string]map[string]string{}
	projectPrimaryNode := map[string]string{}

	for _, p := range scanned {
		ident, err := s.opts.Env.ProjectIdentity(p.Root)
		if err != nil {
			continue
		}
		pid := ident.ID
		projName := p.Name
		if projName == "" {
			projName = filepath.Base(p.Root)
		}
		pContainers := byProject[pid]
		pView := s.view(ctx, p)
		var pCPU float64
		var pMemBytes uint64
		for _, c := range pContainers {
			if u, ok := usageByID[c.ID]; ok {
				pCPU += u.CPUPercent
				pMemBytes += u.MemBytes
			}
		}
		pMemMB := float64(pMemBytes) / (1024 * 1024)

		cfg, cfgErr := config.LoadFromFile(p.Root)
		envVars, _, _, _ := readProjectEnvVars(p.Root, ".env")
		envMap := map[string]string{}
		for _, ev := range envVars {
			envMap[ev.Key] = ev.Value
		}
		projectEnvByID[pid] = envMap

		// Build project app nodes.
		appNodeIDs := []string{}
		if cfgErr == nil && len(cfg.Apps) > 0 {
			for idx, app := range cfg.Apps {
				nid := fmt.Sprintf("app:%s:%s", pid, app.Name)
				appState := pView.Status
				if appState != "running" && appState != "partial" {
					appState = "stopped"
				}
				var matchedContainer string
				for _, c := range pContainers {
					if c.Labels[docker.LabelApp] == app.Name {
						matchedContainer = c.Name
						if c.State == "running" {
							appState = "running"
						}
					}
				}
				dbg := app.EffectiveDebugMode()
				sub := app.Runtime
				if app.Version != "" {
					sub += " " + app.Version
				}
				if app.Domain != "" {
					sub += " · " + app.Domain
				}
				node := TopologyNode{
					ID:          nid,
					Kind:        "app",
					Layer:       1,
					Label:       projName + " / " + app.Name,
					Subtitle:    sub,
					ProjectID:   pid,
					ProjectName: projName,
					Status:      appState,
					Runtime:     app.Runtime,
					Domain:      app.Domain,
					URL:         s.opts.Env.SiteURL(app.Domain, cfg.Domain.TLS),
					TLS:         cfg.Domain.TLS,
					DebugMode:   dbg,
					Chaos:       activeChaos[pid],
					Container:   matchedContainer,
				}
				if idx == 0 {
					node.CPUPercent = pCPU
					node.MemMB = pMemMB
					projectPrimaryNode[pid] = nid
				}
				addNode(node)
				appNodeIDs = append(appNodeIDs, nid)
				if app.Domain != "" {
					domainToNode[strings.ToLower(app.Domain)] = nid
				}
				serviceNameToNode[strings.ToLower(projName)] = nid
				serviceNameToNode[strings.ToLower(filepath.Base(p.Root))] = nid

				// Edge: Router -> App
				proto := "HTTP"
				if cfg.Domain.TLS {
					proto = "HTTPS"
				}
				addEdge(TopologyEdge{
					Source:   "infra:router",
					Target:   nid,
					Label:    proto + " " + app.Domain,
					Kind:     "http",
					Animated: appState == "running" && routerState == "running",
				})
			}

			// Worker nodes.
			for _, w := range cfg.Workers {
				wid := fmt.Sprintf("worker:%s:%s", pid, w.Name)
				wState := "stopped"
				wCont := ""
				for _, c := range pContainers {
					if c.Labels[docker.LabelWorker] == w.Name {
						wState = c.State
						wCont = c.Name
					}
				}
				addNode(TopologyNode{
					ID:          wid,
					Kind:        "worker",
					Layer:       1,
					Label:       projName + " · " + w.Name,
					Subtitle:    "worker · " + w.Command,
					ProjectID:   pid,
					ProjectName: projName,
					Status:      wState,
					Container:   wCont,
				})
				if len(appNodeIDs) > 0 {
					addEdge(TopologyEdge{
						Source:   appNodeIDs[0],
						Target:   wid,
						Label:    "queue",
						Kind:     "service",
						Animated: wState == "running",
					})
				}
			}
		} else {
			// Fallback single node for unconfigured/compose-only projects.
			nid := "app:" + pid
			state := pView.Status
			if state != "running" && state != "partial" {
				state = "stopped"
			}
			addNode(TopologyNode{
				ID:          nid,
				Kind:        "app",
				Layer:       1,
				Label:       projName,
				Subtitle:    p.Apps,
				ProjectID:   pid,
				ProjectName: projName,
				Status:      state,
				Chaos:       activeChaos[pid],
				CPUPercent:  pCPU,
				MemMB:       pMemMB,
			})
			appNodeIDs = append(appNodeIDs, nid)
			projectPrimaryNode[pid] = nid
			serviceNameToNode[strings.ToLower(projName)] = nid
		}

		primaryApp := ""
		if len(appNodeIDs) > 0 {
			primaryApp = appNodeIDs[0]
		}

		// Project-dedicated DB, Redis, Mailpit containers & config services.
		hasPrivateDB := false
		hasPrivateRedis := false
		hasPrivateMail := false

		for _, c := range pContainers {
			img := strings.ToLower(c.Image)
			if eng := dbEngine(img); eng != "" {
				hasPrivateDB = true
				dbID := "db:" + c.Name
				addNode(TopologyNode{
					ID:          dbID,
					Kind:        "database",
					Layer:       2,
					Label:       projName + " DB (" + eng + ")",
					Subtitle:    c.Image,
					ProjectID:   pid,
					ProjectName: projName,
					Status:      c.State,
					Container:   c.Name,
				})
				for _, aid := range appNodeIDs {
					addEdge(TopologyEdge{
						Source:   aid,
						Target:   dbID,
						Label:    eng,
						Kind:     "db",
						Animated: c.State == "running",
					})
				}
			} else if c.Service == docker.ServiceRedis || isRedisImage(img) {
				hasPrivateRedis = true
				rID := "cache:" + c.Name
				addNode(TopologyNode{
					ID:          rID,
					Kind:        "cache",
					Layer:       2,
					Label:       projName + " Redis",
					Subtitle:    c.Image,
					ProjectID:   pid,
					ProjectName: projName,
					Status:      c.State,
					Container:   c.Name,
				})
				for _, aid := range appNodeIDs {
					addEdge(TopologyEdge{
						Source:   aid,
						Target:   rID,
						Label:    "redis",
						Kind:     "cache",
						Animated: c.State == "running",
					})
				}
			} else if strings.Contains(img, "mailpit") {
				hasPrivateMail = true
				mID := "mail:" + c.Name
				addNode(TopologyNode{
					ID:          mID,
					Kind:        "mail",
					Layer:       2,
					Label:       projName + " Mailpit",
					Subtitle:    c.Image,
					ProjectID:   pid,
					ProjectName: projName,
					Status:      c.State,
					Container:   c.Name,
				})
				if primaryApp != "" {
					addEdge(TopologyEdge{
						Source:   primaryApp,
						Target:   mID,
						Label:    "smtp",
						Kind:     "mail",
						Animated: c.State == "running",
					})
				}
			}
		}

		// Config-declared services (when project is stopped so containers aren't running yet).
		if cfgErr == nil && primaryApp != "" {
			if cfg.Services.Database.Type != "" && !hasPrivateDB {
				dbID := "db:" + pid
				addNode(TopologyNode{
					ID:          dbID,
					Kind:        "database",
					Layer:       2,
					Label:       projName + " DB (" + cfg.Services.Database.Type + ")",
					Subtitle:    cfg.Services.Database.Type + " " + cfg.Services.Database.Version,
					ProjectID:   pid,
					ProjectName: projName,
					Status:      "stopped",
				})
				addEdge(TopologyEdge{Source: primaryApp, Target: dbID, Label: cfg.Services.Database.Type, Kind: "db"})
			} else if cfg.Services.Database.Shared != "" {
				if sharedID := sharedByKind[strings.ToLower(cfg.Services.Database.Shared)]; sharedID != "" {
					addEdge(TopologyEdge{Source: primaryApp, Target: sharedID, Label: "shared db", Kind: "db"})
				}
			}
			if cfg.Services.Redis.Enabled && !hasPrivateRedis {
				rID := "cache:" + pid
				addNode(TopologyNode{
					ID:          rID,
					Kind:        "cache",
					Layer:       2,
					Label:       projName + " Redis",
					Subtitle:    "redis:" + cfg.Services.Redis.Version,
					ProjectID:   pid,
					ProjectName: projName,
					Status:      "stopped",
				})
				addEdge(TopologyEdge{Source: primaryApp, Target: rID, Label: "redis", Kind: "cache"})
			}
		}

		// Link .env references to shared services (Redis, Mailpit, MinIO, shared DB).
		if primaryApp != "" {
			if !hasPrivateRedis {
				rh := strings.ToLower(envMap["REDIS_HOST"] + " " + envMap["REDIS_URL"])
				if strings.Contains(rh, "redis") {
					if sharedID := sharedByKind["redis"]; sharedID != "" {
						addEdge(TopologyEdge{Source: primaryApp, Target: sharedID, Label: "redis", Kind: "cache", Animated: nodesMap[sharedID].Status == "running"})
					}
				}
			}
			if !hasPrivateMail {
				mh := strings.ToLower(envMap["MAIL_HOST"] + " " + envMap["SMTP_HOST"])
				if strings.Contains(mh, "mailpit") {
					if sharedID := sharedByKind["mail"]; sharedID != "" {
						addEdge(TopologyEdge{Source: primaryApp, Target: sharedID, Label: "smtp", Kind: "mail", Animated: nodesMap[sharedID].Status == "running"})
					}
				}
			}
			s3Ref := strings.ToLower(envMap["AWS_ENDPOINT"] + " " + envMap["MINIO_ENDPOINT"] + " " + envMap["FILESYSTEM_DISK"])
			if strings.Contains(s3Ref, "minio") || strings.Contains(s3Ref, "s3") {
				if sharedID := sharedByKind["storage"]; sharedID != "" {
					addEdge(TopologyEdge{Source: primaryApp, Target: sharedID, Label: "s3", Kind: "storage", Animated: nodesMap[sharedID].Status == "running"})
				}
			}
			if !hasPrivateDB {
				dbh := strings.ToLower(envMap["DB_HOST"] + " " + envMap["DATABASE_URL"])
				if strings.Contains(dbh, "mariadb") || strings.Contains(dbh, "sld-mariadb") {
					if sharedID := sharedByKind["mariadb"]; sharedID != "" {
						addEdge(TopologyEdge{Source: primaryApp, Target: sharedID, Label: "mariadb", Kind: "db", Animated: nodesMap[sharedID].Status == "running"})
					}
				} else if strings.Contains(dbh, "postgres") {
					if sharedID := sharedByKind["postgres"]; sharedID != "" {
						addEdge(TopologyEdge{Source: primaryApp, Target: sharedID, Label: "postgres", Kind: "db", Animated: nodesMap[sharedID].Status == "running"})
					}
				}
			}
		}
	}

	// 4. Cross-project HTTP dependencies detected from .env URLs (exact hostname match).
	for pid, envMap := range projectEnvByID {
		src := projectPrimaryNode[pid]
		if src == "" {
			continue
		}
		for k, v := range envMap {
			if k == "APP_URL" {
				continue
			}
			u, err := url.Parse(strings.TrimSpace(v))
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
				continue
			}
			host := strings.ToLower(u.Hostname())
			if host == "" {
				continue
			}
			if dst, ok := domainToNode[host]; ok && dst != src {
				addEdge(TopologyEdge{
					Source:   src,
					Target:   dst,
					Label:    k,
					Kind:     "service",
					Animated: nodesMap[src].Status == "running" && nodesMap[dst].Status == "running",
				})
			}
		}
	}

	// 5. Live service-to-service edges observed in OpenTelemetry traces!
	otelEdgeCount := 0
	if s.otel != nil {
		if traces, ok := s.otel.list("", 50)["traces"].([]OtelTrace); ok {
			pairCounts := map[[2]string]int{}
			for _, tr := range traces {
				spanSvc := map[string]string{}
				for _, sp := range tr.Spans {
					spanSvc[sp.SpanID] = strings.ToLower(sp.Service)
				}
				for _, sp := range tr.Spans {
					if sp.ParentSpanID == "" {
						continue
					}
					pSvc := spanSvc[sp.ParentSpanID]
					cSvc := strings.ToLower(sp.Service)
					if pSvc != "" && cSvc != "" && pSvc != cSvc {
						pairCounts[[2]string{pSvc, cSvc}]++
					}
				}
			}
			for pair, cnt := range pairCounts {
				srcNode := serviceNameToNode[pair[0]]
				dstNode := serviceNameToNode[pair[1]]
				if srcNode == "" {
					srcNode = "otel:" + pair[0]
					addNode(TopologyNode{ID: srcNode, Kind: "app", Layer: 1, Label: pair[0], Subtitle: "OTel service", Status: "running"})
				}
				if dstNode == "" {
					dstNode = "otel:" + pair[1]
					addNode(TopologyNode{ID: dstNode, Kind: "app", Layer: 1, Label: pair[1], Subtitle: "OTel service", Status: "running"})
				}
				if srcNode != dstNode {
					addEdge(TopologyEdge{
						Source:   srcNode,
						Target:   dstNode,
						Label:    fmt.Sprintf("otel (%d)", cnt),
						Kind:     "otel",
						Animated: true,
					})
					otelEdgeCount++
				}
			}
		}
	}

	nodes := make([]TopologyNode, 0, len(nodesMap))
	runningCount := 0
	for _, n := range nodesMap {
		if n.Status == "running" {
			runningCount++
		}
		nodes = append(nodes, *n)
	}
	sort.Slice(nodes, func(i, j int) bool {
		if nodes[i].Layer != nodes[j].Layer {
			return nodes[i].Layer < nodes[j].Layer
		}
		return nodes[i].Label < nodes[j].Label
	})

	edges := make([]TopologyEdge, 0, len(edgesMap))
	for _, e := range edgesMap {
		edges = append(edges, e)
	}
	sort.Slice(edges, func(i, j int) bool { return edges[i].ID < edges[j].ID })

	return topologyResponse{
		Nodes: nodes,
		Edges: edges,
		Summary: topologySummary{
			TotalNodes:     len(nodes),
			RunningNodes:   runningCount,
			TotalEdges:     len(edges),
			Projects:       len(scanned),
			SharedServices: sharedServicesCount,
			OtelEdges:      otelEdgeCount,
		},
	}
}

