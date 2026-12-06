package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
)

// --- sld mcp (stdio bridge + client config helper) ---

var mcpCmd = &cobra.Command{
	Use:   "mcp",
	Short: "Run a local Model Context Protocol (MCP) stdio server for AI coding agents",
	Long: `Bridges standard MCP JSON-RPC 2.0 over stdin/stdout to your running SLD
control plane (SLD_URL, default http://127.0.0.1:2025, with SLD_TOKEN).
Use this inside Antigravity, Cursor, or Claude Code MCP settings.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		client := newAPIClient()
		scanner := bufio.NewScanner(os.Stdin)
		scanner.Buffer(make([]byte, 64<<10), 4<<20)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var probe struct {
				Method string          `json:"method"`
				ID     json.RawMessage `json:"id"`
			}
			_ = json.Unmarshal([]byte(line), &probe)

			req, err := http.NewRequest(http.MethodPost, client.baseURL+"/api/v2/mcp", bytes.NewBufferString(line))
			if err != nil {
				writeMCPErrorLine(probe.ID, -32603, err.Error())
				continue
			}
			req.Header.Set("Content-Type", "application/json")
			if client.token != "" {
				req.Header.Set("Authorization", "Bearer "+client.token)
			}
			resp, err := client.http.Do(req)
			if err != nil {
				if len(probe.ID) > 0 {
					writeMCPErrorLine(probe.ID, -32000, err.Error())
				}
				continue
			}
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusAccepted || len(bytes.TrimSpace(raw)) == 0 {
				continue
			}
			if resp.StatusCode >= 400 {
				if len(probe.ID) > 0 {
					writeMCPErrorLine(probe.ID, -32000, fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw))))
				}
				continue
			}
			var compact bytes.Buffer
			if json.Compact(&compact, raw) == nil {
				fmt.Println(compact.String())
			} else {
				fmt.Println(strings.TrimSpace(string(raw)))
			}
		}
		return scanner.Err()
	},
}

func writeMCPErrorLine(id json.RawMessage, code int, msg string) {
	if len(id) == 0 {
		id = json.RawMessage(`null`)
	}
	payload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error": map[string]any{
			"code":    code,
			"message": msg,
		},
	})
	fmt.Println(string(payload))
}

var mcpConfigCmd = &cobra.Command{
	Use:   "config",
	Short: "Print ready-to-paste MCP client JSON configs (HTTP, Docker stdio, Host stdio)",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		var res struct {
			HTTPURL string            `json:"http_url"`
			Configs map[string]string `json:"configs"`
		}
		if err := newAPIClient().do(http.MethodGet, "/api/v2/mcp/config", nil, &res); err != nil {
			return err
		}
		fmt.Printf("MCP Endpoint: %s\n\n", res.HTTPURL)
		fmt.Println("=== HTTP Streamable / Bearer Auth ===")
		fmt.Println(res.Configs["http"])
		fmt.Println("\n=== Stdio via Docker Exec (recommended) ===")
		fmt.Println(res.Configs["stdio_docker"])
		fmt.Println("\n=== Stdio via Host CLI ===")
		fmt.Println(res.Configs["stdio_host"])
		return nil
	},
}

// --- sld traces ---

var tracesService string
var tracesLimit int

var tracesCmd = &cobra.Command{
	Use:   "traces",
	Short: "List recent OpenTelemetry traces captured by SLD's OTLP collector",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		q := url.Values{}
		if tracesService != "" {
			q.Set("service", tracesService)
		}
		if tracesLimit > 0 {
			q.Set("limit", fmt.Sprintf("%d", tracesLimit))
		}
		path := "/api/v2/otel/traces"
		if enc := q.Encode(); enc != "" {
			path += "?" + enc
		}
		var res struct {
			Traces []struct {
				TraceID    string   `json:"trace_id"`
				RootName   string   `json:"root_name"`
				RootSvc    string   `json:"root_service"`
				Services   []string `json:"services"`
				DurationMs float64  `json:"duration_ms"`
				SpanCount  int      `json:"span_count"`
				ErrorCount int      `json:"error_count"`
				SQLCount   int      `json:"sql_count"`
			} `json:"traces"`
		}
		if err := newAPIClient().do(http.MethodGet, path, nil, &res); err != nil {
			return err
		}
		if len(res.Traces) == 0 {
			fmt.Println("No OpenTelemetry traces collected yet.")
			return nil
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "TRACE ID\tSERVICE\tROOT SPAN\tSPANS\tSQL\tERRORS\tDURATION")
		for _, t := range res.Traces {
			tid := t.TraceID
			if len(tid) > 12 {
				tid = tid[:12]
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d\t%d\t%.1f ms\n",
				tid, t.RootSvc, t.RootName, t.SpanCount, t.SQLCount, t.ErrorCount, t.DurationMs)
		}
		return tw.Flush()
	},
}

// --- sld sql-profile <project> ---

var (
	sqlProfToggle string
	sqlProfReset  bool
)

var sqlProfileCmd = &cobra.Command{
	Use:   "sql-profile <project>",
	Short: "Inspect SQL query digests, slow queries, missing indexes, and N+1 bursts for a project",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		client := newAPIClient()
		pid, pname, err := resolveProjectID(client, args[0])
		if err != nil {
			return err
		}
		if sqlProfReset {
			if err := client.do(http.MethodPost, "/api/v2/projects/"+url.PathEscape(pid)+"/sql-profiler/reset", map[string]any{}, nil); err != nil {
				return err
			}
			fmt.Printf("✅ Reset SQL profiler stats for %s\n", pname)
			return nil
		}
		if sqlProfToggle != "" {
			on := strings.EqualFold(sqlProfToggle, "on") || strings.EqualFold(sqlProfToggle, "true") || sqlProfToggle == "1"
			if err := client.do(http.MethodPost, "/api/v2/projects/"+url.PathEscape(pid)+"/sql-profiler/toggle", map[string]any{"enabled": on}, nil); err != nil {
				return err
			}
			fmt.Printf("✅ General SQL capture for %s set to %v\n", pname, on)
			return nil
		}
		var res struct {
			Engine       string `json:"engine"`
			Database     string `json:"database"`
			GeneralLogOn bool   `json:"general_log_on"`
			Summary      struct {
				UniqueFingerprints int     `json:"unique_fingerprints"`
				TotalExecutions    int     `json:"total_executions"`
				SlowQueries        int     `json:"slow_queries"`
				NPlusOneCount      int     `json:"n_plus_one_count"`
				NoIndexQueries     int     `json:"no_index_queries"`
				SlowestAvgMs       float64 `json:"slowest_avg_ms"`
			} `json:"summary"`
			Digests []struct {
				Fingerprint string  `json:"fingerprint"`
				Count       int     `json:"count"`
				AvgMs       float64 `json:"avg_ms"`
				MaxMs       float64 `json:"max_ms"`
				NoIndexUsed int64   `json:"no_index_used"`
			} `json:"digests"`
			NPlusOne []struct {
				Severity    string `json:"severity"`
				Count       int    `json:"count"`
				WindowLabel string `json:"window_label"`
				Fingerprint string `json:"fingerprint"`
			} `json:"n_plus_one"`
			Note string `json:"note"`
		}
		if err := client.do(http.MethodGet, "/api/v2/projects/"+url.PathEscape(pid)+"/sql-profiler", nil, &res); err != nil {
			return err
		}
		fmt.Printf("SQL Profile: %s (%s · %s, live_log=%v)\n", pname, res.Engine, res.Database, res.GeneralLogOn)
		fmt.Printf("  Digests: %d | Calls: %d | Slow: %d | N+1 alerts: %d | No-index: %d | Slowest avg: %.1f ms\n",
			res.Summary.UniqueFingerprints, res.Summary.TotalExecutions, res.Summary.SlowQueries,
			res.Summary.NPlusOneCount, res.Summary.NoIndexQueries, res.Summary.SlowestAvgMs)
		if len(res.NPlusOne) > 0 {
			fmt.Println("\nN+1 Alerts:")
			for _, a := range res.NPlusOne {
				fmt.Printf("  [%s] x%d (%s) %s\n", strings.ToUpper(a.Severity), a.Count, a.WindowLabel, a.Fingerprint)
			}
		}
		if len(res.Digests) > 0 {
			fmt.Println("\nTop Fingerprints:")
			tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "  CALLS\tAVG MS\tMAX MS\tNO-IDX\tFINGERPRINT")
			limit := len(res.Digests)
			if limit > 15 {
				limit = 15
			}
			for _, d := range res.Digests[:limit] {
				fp := d.Fingerprint
				if len(fp) > 75 {
					fp = fp[:75] + "…"
				}
				fmt.Fprintf(tw, "  %d\t%.1f\t%.1f\t%d\t%s\n", d.Count, d.AvgMs, d.MaxMs, d.NoIndexUsed, fp)
			}
			_ = tw.Flush()
		}
		if res.Note != "" {
			fmt.Printf("\nNote: %s\n", res.Note)
		}
		return nil
	},
}

func init() {
	mcpCmd.AddCommand(mcpConfigCmd)

	tracesCmd.Flags().StringVar(&tracesService, "service", "", "Filter traces by service.name")
	tracesCmd.Flags().IntVar(&tracesLimit, "limit", 25, "Max traces to list")

	sqlProfileCmd.Flags().StringVar(&sqlProfToggle, "toggle", "", "Turn live MySQL/MariaDB general_log capture on or off (on|off)")
	sqlProfileCmd.Flags().BoolVar(&sqlProfReset, "reset", false, "Reset captured SQL profiler stats")

	rootCmd.AddCommand(mcpCmd, tracesCmd, sqlProfileCmd)
}

