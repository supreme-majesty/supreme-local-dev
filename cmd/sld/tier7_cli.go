package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
)

// resolveProjectID accepts either a project ID or case-insensitive project name/folder.
func resolveProjectID(client *apiClient, ref string) (string, string, error) {
	var projects []struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Folder string `json:"folder"`
	}
	if err := client.do(http.MethodGet, "/api/v2/projects", nil, &projects); err != nil {
		return "", "", err
	}
	needle := strings.ToLower(strings.TrimSpace(ref))
	for _, p := range projects {
		if strings.ToLower(p.ID) == needle || strings.ToLower(p.Name) == needle || strings.ToLower(p.Folder) == needle {
			return p.ID, p.Name, nil
		}
	}
	return "", "", fmt.Errorf("project %q not found", ref)
}

// --- sld plugins uninstall <id> ---

var pluginsUninstallCmd = &cobra.Command{
	Use:   "uninstall <plugin-id>",
	Short: "Stop and remove a standalone plugin container (keeps data volume)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		id := strings.ToLower(strings.TrimSpace(args[0]))
		if err := newAPIClient().do(http.MethodPost, "/api/plugins/uninstall", map[string]any{"id": id}, nil); err != nil {
			return err
		}
		fmt.Printf("✅ Uninstalled plugin %q (data volume preserved)\n", id)
		return nil
	},
}

// --- sld bench <host> [uri] ---

var (
	benchRequests    int
	benchConcurrency int
	benchMethod      string
	benchHTTPS       bool
	benchData        string
)

var benchCmd = &cobra.Command{
	Use:   "bench <host> [uri]",
	Short: "Run a local concurrent HTTP load benchmark against an SLD project domain",
	Args:  cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		host := strings.TrimSpace(args[0])
		inferredHTTPS := strings.HasPrefix(strings.ToLower(host), "https://")
		if inferredHTTPS {
			host = host[len("https://"):]
		} else if strings.HasPrefix(strings.ToLower(host), "http://") {
			host = host[len("http://"):]
		}
		uri := "/"
		if len(args) == 2 {
			uri = args[1]
		} else if idx := strings.IndexByte(host, '/'); idx >= 0 {
			uri = host[idx:]
			host = host[:idx]
		}
		if !strings.HasPrefix(uri, "/") {
			uri = "/" + uri
		}
		scheme := "http"
		if benchHTTPS || inferredHTTPS {
			scheme = "https"
		}
		client := newAPIClient()
		client.http.Timeout = 120 * time.Second
		var res struct {
			Host            string         `json:"host"`
			Method          string         `json:"method"`
			URI             string         `json:"uri"`
			TotalRequests   int            `json:"total_requests"`
			Concurrency     int            `json:"concurrency"`
			Succeeded       int            `json:"succeeded"`
			Failed          int            `json:"failed"`
			TransportErrors int            `json:"transport_errors"`
			DurationMs      float64        `json:"duration_ms"`
			RPS             float64        `json:"rps"`
			MinMs           float64        `json:"min_ms"`
			AvgMs           float64        `json:"avg_ms"`
			P50Ms           float64        `json:"p50_ms"`
			P95Ms           float64        `json:"p95_ms"`
			P99Ms           float64        `json:"p99_ms"`
			MaxMs           float64        `json:"max_ms"`
			StatusCodes     map[string]int `json:"status_codes"`
			SampleError     string         `json:"sample_error"`
		}
		payload := map[string]any{
			"host":        host,
			"scheme":      scheme,
			"method":      strings.ToUpper(benchMethod),
			"uri":         uri,
			"requests":    benchRequests,
			"concurrency": benchConcurrency,
		}
		if benchData != "" {
			payload["body"] = benchData
			payload["content_type"] = "application/json"
		}
		if err := client.do(http.MethodPost, "/api/v2/xray/benchmark", payload, &res); err != nil {
			return err
		}
		fmt.Printf("Benchmark %s %s://%s%s (%d reqs @ %dx concurrency in %.2fs)\n",
			res.Method, scheme, res.Host, res.URI, res.TotalRequests, res.Concurrency, res.DurationMs/1000.0)
		fmt.Printf("  Throughput : %.1f req/s (ok: %d, failed: %d)\n", res.RPS, res.Succeeded, res.Failed)
		fmt.Printf("  Latency ms : min %.1f | avg %.1f | p50 %.1f | p95 %.1f | p99 %.1f | max %.1f\n",
			res.MinMs, res.AvgMs, res.P50Ms, res.P95Ms, res.P99Ms, res.MaxMs)
		if len(res.StatusCodes) > 0 {
			codes := make([]string, 0, len(res.StatusCodes))
			for k := range res.StatusCodes {
				codes = append(codes, k)
			}
			sort.Strings(codes)
			parts := make([]string, 0, len(codes))
			for _, c := range codes {
				parts = append(parts, fmt.Sprintf("%s=%d", c, res.StatusCodes[c]))
			}
			fmt.Printf("  Statuses   : %s\n", strings.Join(parts, ", "))
		}
		if res.SampleError != "" {
			fmt.Printf("  Sample err : %s\n", res.SampleError)
		}
		return nil
	},
}

// --- sld chaos [status|on|off] ---

var (
	chaosDelayMs   int
	chaosJitterMs  int
	chaosErrorRate int
	chaosStatus    int
	chaosDuration  int
)

var chaosCmd = &cobra.Command{
	Use:   "chaos",
	Short: "Manage per-project fault & latency injection (Local Chaos Proxy)",
	RunE: func(cmd *cobra.Command, args []string) error {
		return listChaosRules()
	},
}

var chaosStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "List active Chaos Simulator rules",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return listChaosRules()
	},
}

func listChaosRules() error {
	var resp struct {
		Rules []struct {
			ProjectID   string    `json:"project_id"`
			ProjectName string    `json:"project_name"`
			DelayMs     int       `json:"delay_ms"`
			JitterMs    int       `json:"jitter_ms"`
			ErrorRate   int       `json:"error_rate"`
			ErrorStatus int       `json:"error_status"`
			ExpiresAt   time.Time `json:"expires_at"`
			Hosts       []string  `json:"hosts"`
		} `json:"rules"`
	}
	if err := newAPIClient().do(http.MethodGet, "/api/v2/chaos", nil, &resp); err != nil {
		return err
	}
	if len(resp.Rules) == 0 {
		fmt.Println("No active chaos rules.")
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "PROJECT\tHOSTS\tDELAY\tERRORS\tEXPIRES")
	for _, r := range resp.Rules {
		fmt.Fprintf(tw, "%s\t%s\t+%dms (±%dms)\t%d%% HTTP %d\t%s\n",
			r.ProjectName, strings.Join(r.Hosts, ","), r.DelayMs, r.JitterMs, r.ErrorRate, r.ErrorStatus,
			r.ExpiresAt.Local().Format("15:04:05"))
	}
	return tw.Flush()
}

var chaosOnCmd = &cobra.Command{
	Use:   "on <project>",
	Short: "Enable latency and/or HTTP error injection on a running project",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		client := newAPIClient()
		id, name, err := resolveProjectID(client, args[0])
		if err != nil {
			return err
		}
		var out struct {
			Hosts     []string  `json:"hosts"`
			ExpiresAt time.Time `json:"expires_at"`
		}
		err = client.do(http.MethodPut, "/api/v2/projects/"+url.PathEscape(id)+"/chaos", map[string]any{
			"enabled":          true,
			"delay_ms":         chaosDelayMs,
			"jitter_ms":        chaosJitterMs,
			"error_rate":       chaosErrorRate,
			"error_status":     chaosStatus,
			"duration_minutes": chaosDuration,
		}, &out)
		if err != nil {
			return err
		}
		fmt.Printf("✅ Chaos active on %s (%s): +%dms (±%dms), %d%% HTTP %d — auto-off at %s\n",
			name, strings.Join(out.Hosts, ", "), chaosDelayMs, chaosJitterMs, chaosErrorRate, chaosStatus,
			out.ExpiresAt.Local().Format("15:04:05"))
		return nil
	},
}

var chaosOffCmd = &cobra.Command{
	Use:   "off <project>",
	Short: "Disable fault/latency injection on a project",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		client := newAPIClient()
		id, name, err := resolveProjectID(client, args[0])
		if err != nil {
			return err
		}
		if err := client.do(http.MethodPut, "/api/v2/projects/"+url.PathEscape(id)+"/chaos", map[string]any{"enabled": false}, nil); err != nil {
			return err
		}
		fmt.Printf("✅ Chaos disabled on %s\n", name)
		return nil
	},
}

// --- sld bundle <export|import> ---

var (
	bundleOutFile       string
	bundleNoDB          bool
	bundleDryRun        bool
	bundleRestoreConfig bool
)

var bundleCmd = &cobra.Command{
	Use:   "backup",
	Short: "Export or import portable project backup bundles (.tar.gz)",
}

func formatRawHTTPError(c *apiClient, action string, status int, raw []byte) error {
	if status == http.StatusUnauthorized {
		return fmt.Errorf("unauthorized at %s — export SLD_TOKEN=<admin-token> (run `sld token` to issue one)", c.baseURL)
	}
	var apiErr struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &apiErr) == nil && apiErr.Error != "" {
		return fmt.Errorf("%s failed: %s", action, apiErr.Error)
	}
	return fmt.Errorf("%s failed (HTTP %d): %s", action, status, strings.TrimSpace(string(raw)))
}

var bundleExportCmd = &cobra.Command{
	Use:   "export <project>",
	Short: "Download a secret-redacted project backup bundle (.tar.gz)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		client := newAPIClient()
		client.http.Timeout = 5 * time.Minute
		id, name, err := resolveProjectID(client, args[0])
		if err != nil {
			return err
		}
		includeDB := "1"
		if bundleNoDB {
			includeDB = "0"
		}
		req, err := http.NewRequest(http.MethodGet, client.baseURL+"/api/v2/projects/"+url.PathEscape(id)+"/bundle?include_db="+includeDB, nil)
		if err != nil {
			return err
		}
		if client.token != "" {
			req.Header.Set("Authorization", "Bearer "+client.token)
		}
		resp, err := client.http.Do(req)
		if err != nil {
			return fmt.Errorf("could not reach SLD control plane at %s: %w", client.baseURL, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
			return formatRawHTTPError(client, "export", resp.StatusCode, raw)
		}
		outPath := strings.TrimSpace(bundleOutFile)
		if outPath == "" {
			outPath = fmt.Sprintf("%s-sld-bundle-%s.tar.gz", strings.ToLower(strings.ReplaceAll(name, " ", "-")), time.Now().Format("20060102-150405"))
		}
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil && filepath.Dir(outPath) != "." {
			return err
		}
		f, err := os.Create(outPath)
		if err != nil {
			return err
		}
		n, copyErr := io.Copy(f, resp.Body)
		closeErr := f.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		fmt.Printf("✅ Exported %s (%s)\n", outPath, formatHumanBytes(n))
		return nil
	},
}

var bundleImportCmd = &cobra.Command{
	Use:   "import <project> <bundle.tar.gz>",
	Short: "Preview or import a portable project bundle (.tar.gz)",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		client := newAPIClient()
		client.http.Timeout = 5 * time.Minute
		id, name, err := resolveProjectID(client, args[0])
		if err != nil {
			return err
		}
		f, err := os.Open(args[1])
		if err != nil {
			return err
		}
		defer f.Close()

		q := url.Values{}
		if bundleDryRun {
			q.Set("dry_run", "1")
		}
		if bundleRestoreConfig {
			q.Set("restore_config", "1")
		}
		if bundleNoDB {
			q.Set("restore_db", "0")
		}
		endpoint := client.baseURL + "/api/v2/projects/" + url.PathEscape(id) + "/bundle/import?" + q.Encode()
		req, err := http.NewRequest(http.MethodPost, endpoint, f)
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/gzip")
		if client.token != "" {
			req.Header.Set("Authorization", "Bearer "+client.token)
		}
		resp, err := client.http.Do(req)
		if err != nil {
			return fmt.Errorf("could not reach SLD control plane at %s: %w", client.baseURL, err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if resp.StatusCode >= 400 {
			return formatRawHTTPError(client, "import", resp.StatusCode, raw)
		}
		var out struct {
			Preview bool     `json:"preview"`
			Summary []string `json:"summary"`
		}
		if len(raw) == 0 {
			return errors.New("empty response from server")
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			return err
		}
		if out.Preview {
			fmt.Printf("Dry-run preview for %s:\n", name)
		} else {
			fmt.Printf("✅ Imported bundle into %s:\n", name)
		}
		for _, line := range out.Summary {
			fmt.Printf("  • %s\n", line)
		}
		return nil
	},
}

func init() {
	pluginsCmd.AddCommand(pluginsUninstallCmd)

	benchCmd.Flags().IntVarP(&benchRequests, "requests", "n", 50, "Total HTTP requests (1-500)")
	benchCmd.Flags().IntVarP(&benchConcurrency, "concurrency", "c", 5, "Concurrent workers (1-20)")
	benchCmd.Flags().StringVarP(&benchMethod, "method", "X", "GET", "HTTP method")
	benchCmd.Flags().BoolVar(&benchHTTPS, "https", false, "Send X-Forwarded-Proto: https")
	benchCmd.Flags().StringVarP(&benchData, "data", "d", "", "Optional JSON request body")

	chaosOnCmd.Flags().IntVar(&chaosDelayMs, "delay", 500, "Fixed delay in ms (0-5000)")
	chaosOnCmd.Flags().IntVar(&chaosJitterMs, "jitter", 100, "Random jitter in ms (0-2000)")
	chaosOnCmd.Flags().IntVar(&chaosErrorRate, "error-rate", 0, "Injected error percentage (0-100)")
	chaosOnCmd.Flags().IntVar(&chaosStatus, "status", 503, "Injected HTTP error status (429|500|502|503)")
	chaosOnCmd.Flags().IntVar(&chaosDuration, "duration", 15, "Auto-expire duration in minutes (1-120)")
	chaosCmd.AddCommand(chaosStatusCmd, chaosOnCmd, chaosOffCmd)

	bundleExportCmd.Flags().StringVarP(&bundleOutFile, "out", "o", "", "Output .tar.gz file path")
	bundleExportCmd.Flags().BoolVar(&bundleNoDB, "no-db", false, "Skip including latest DB checkpoint")
	bundleImportCmd.Flags().BoolVar(&bundleDryRun, "dry-run", false, "Preview bundle contents without modifying anything")
	bundleImportCmd.Flags().BoolVar(&bundleRestoreConfig, "restore-config", false, "Overwrite .sld/config.yaml from bundle")
	bundleImportCmd.Flags().BoolVar(&bundleNoDB, "no-db", false, "Skip saving DB checkpoint from bundle")
	bundleCmd.AddCommand(bundleExportCmd, bundleImportCmd)

	rootCmd.AddCommand(benchCmd, chaosCmd, bundleCmd)
}
