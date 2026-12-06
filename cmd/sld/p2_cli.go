package main

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
)

// --- sld debug <project> <app> <off|debug|profile> ---

var debugPortFlag int

var debugCmd = &cobra.Command{
	Use:   "debug <project> <app> <off|debug|profile>",
	Short: "Toggle PHP Xdebug, Node --inspect, Python debugpy, or Go pprof mode for an app",
	Args:  cobra.ExactArgs(3),
	RunE: func(cmd *cobra.Command, args []string) error {
		client := newAPIClient()
		pid, pname, err := resolveProjectID(client, args[0])
		if err != nil {
			return err
		}
		appName := strings.TrimSpace(args[1])
		mode := strings.ToLower(strings.TrimSpace(args[2]))
		if mode != "off" && mode != "debug" && mode != "profile" {
			return fmt.Errorf("mode must be off, debug, or profile (got %q)", mode)
		}
		payload := map[string]any{"app": appName, "debug_mode": mode}
		if debugPortFlag > 0 {
			payload["debug_port"] = debugPortFlag
		}
		var res struct {
			Job *struct {
				ID string `json:"id"`
			} `json:"job"`
		}
		if err := client.do(http.MethodPut, "/api/v2/projects/"+url.PathEscape(pid)+"/runtime", payload, &res); err != nil {
			return err
		}
		if res.Job != nil {
			fmt.Printf("✅ Set %s/%s debug mode to %q (reconciling job %s)\n", pname, appName, mode, res.Job.ID)
		} else {
			fmt.Printf("✅ Set %s/%s debug mode to %q (takes effect on next start)\n", pname, appName, mode)
		}
		return nil
	},
}

// --- sld snapshot <list|create|restore|delete> ---

var snapshotLabel string

var snapshotCmd = &cobra.Command{
	Use:     "snapshot",
	Aliases: []string{"snap"},
	Short:   "Capture and restore full-stack Time-Travel Snapshots (DB + Redis + MinIO + .env)",
}

var snapshotListCmd = &cobra.Command{
	Use:   "list <project>",
	Short: "List captured Time-Travel Snapshots for a project",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		client := newAPIClient()
		pid, pname, err := resolveProjectID(client, args[0])
		if err != nil {
			return err
		}
		var res struct {
			Snapshots []struct {
				ID             string    `json:"id"`
				Label          string    `json:"label"`
				CreatedAt      time.Time `json:"created_at"`
				SizeBytes      int64     `json:"size_bytes"`
				HasEnv         bool      `json:"has_env"`
				HasConfig      bool      `json:"has_config"`
				HasDB          bool      `json:"has_db"`
				HasRedis       bool      `json:"has_redis"`
				HasStorage     bool      `json:"has_storage"`
				RedisKeys      int       `json:"redis_keys"`
				StorageObjects int       `json:"storage_objects"`
			} `json:"snapshots"`
		}
		if err := client.do(http.MethodGet, "/api/v2/projects/"+url.PathEscape(pid)+"/snapshots", nil, &res); err != nil {
			return err
		}
		if len(res.Snapshots) == 0 {
			fmt.Printf("No snapshots found for %s.\n", pname)
			return nil
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tLABEL\tSIZE\tCOMPONENTS\tCREATED")
		for _, s := range res.Snapshots {
			var parts []string
			if s.HasEnv {
				parts = append(parts, "env")
			}
			if s.HasConfig {
				parts = append(parts, "config")
			}
			if s.HasDB {
				parts = append(parts, "db")
			}
			if s.HasRedis {
				parts = append(parts, fmt.Sprintf("redis(%d)", s.RedisKeys))
			}
			if s.HasStorage {
				parts = append(parts, fmt.Sprintf("s3(%d)", s.StorageObjects))
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n",
				s.ID, s.Label, formatHumanBytes(s.SizeBytes), strings.Join(parts, ","), s.CreatedAt.Local().Format("2006-01-02 15:04"))
		}
		return tw.Flush()
	},
}

var snapshotCreateCmd = &cobra.Command{
	Use:   "create <project>",
	Short: "Capture a new full-stack Time-Travel Snapshot for a project",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		client := newAPIClient()
		client.http.Timeout = 3 * time.Minute
		pid, pname, err := resolveProjectID(client, args[0])
		if err != nil {
			return err
		}
		var snap struct {
			ID        string `json:"id"`
			Label     string `json:"label"`
			SizeBytes int64  `json:"size_bytes"`
		}
		if err := client.do(http.MethodPost, "/api/v2/projects/"+url.PathEscape(pid)+"/snapshots", map[string]any{"label": snapshotLabel}, &snap); err != nil {
			return err
		}
		fmt.Printf("✅ Captured snapshot %s for %s (%q, %s)\n", snap.ID, pname, snap.Label, formatHumanBytes(snap.SizeBytes))
		return nil
	},
}

var snapshotRestoreCmd = &cobra.Command{
	Use:   "restore <project> <snapshot-id>",
	Short: "Restore a full-stack Time-Travel Snapshot",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		client := newAPIClient()
		client.http.Timeout = 3 * time.Minute
		pid, pname, err := resolveProjectID(client, args[0])
		if err != nil {
			return err
		}
		var res struct {
			Restored []string `json:"restored"`
			Warnings []string `json:"warnings"`
		}
		if err := client.do(http.MethodPost, "/api/v2/projects/"+url.PathEscape(pid)+"/snapshots/"+url.PathEscape(args[1])+"/restore", map[string]any{}, &res); err != nil {
			return err
		}
		fmt.Printf("✅ Restored snapshot %s into %s:\n", args[1], pname)
		for _, line := range res.Restored {
			fmt.Printf("  • %s\n", line)
		}
		for _, warn := range res.Warnings {
			fmt.Printf("  ⚠️  %s\n", warn)
		}
		return nil
	},
}

var snapshotDeleteCmd = &cobra.Command{
	Use:   "delete <project> <snapshot-id>",
	Short: "Delete a saved Time-Travel Snapshot",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		client := newAPIClient()
		pid, pname, err := resolveProjectID(client, args[0])
		if err != nil {
			return err
		}
		if err := client.do(http.MethodDelete, "/api/v2/projects/"+url.PathEscape(pid)+"/snapshots/"+url.PathEscape(args[1]), nil, nil); err != nil {
			return err
		}
		fmt.Printf("✅ Deleted snapshot %s from %s\n", args[1], pname)
		return nil
	},
}

// --- sld bug-report <project> ---

var (
	bugReportFormat string
	bugReportOut    string
)

var bugReportCmd = &cobra.Command{
	Use:   "bug-report <project>",
	Short: "Export a redacted standalone HTML or JSON diagnostic bug report for a project",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		client := newAPIClient()
		client.http.Timeout = 60 * time.Second
		pid, pname, err := resolveProjectID(client, args[0])
		if err != nil {
			return err
		}
		format := strings.ToLower(strings.TrimSpace(bugReportFormat))
		if format == "" {
			format = "html"
		}
		if format != "html" && format != "json" {
			return fmt.Errorf("unsupported --format %q (use html or json)", bugReportFormat)
		}
		req, err := http.NewRequest(http.MethodGet, client.baseURL+"/api/v2/projects/"+url.PathEscape(pid)+"/bug-report?format="+format, nil)
		if err != nil {
			return err
		}
		if client.token != "" {
			req.Header.Set("Authorization", "Bearer "+client.token)
		}
		resp, err := client.http.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		if err != nil {
			return err
		}
		if resp.StatusCode >= 400 {
			return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
		}
		outPath := bugReportOut
		if outPath == "" {
			safeName := strings.NewReplacer(" ", "-", "/", "-", "\\", "-", "..", "-").Replace(strings.ToLower(pname))
			if safeName == "" {
				safeName = "project"
			}
			outPath = fmt.Sprintf("%s-bug-report.%s", safeName, format)
		}
		if err := os.WriteFile(outPath, raw, 0o600); err != nil {
			return err
		}
		fmt.Printf("✅ Saved %s bug report to %s (%s)\n", strings.ToUpper(format), outPath, formatHumanBytes(int64(len(raw))))
		return nil
	},
}

func init() {
	debugCmd.Flags().IntVar(&debugPortFlag, "port", 0, "Optional custom debug/profiler host port")

	snapshotCreateCmd.Flags().StringVarP(&snapshotLabel, "label", "l", "", "Snapshot label")
	snapshotCmd.AddCommand(snapshotListCmd, snapshotCreateCmd, snapshotRestoreCmd, snapshotDeleteCmd)

	bugReportCmd.Flags().StringVarP(&bugReportFormat, "format", "f", "html", "Output format (html|json)")
	bugReportCmd.Flags().StringVarP(&bugReportOut, "out", "o", "", "Output file path")

	rootCmd.AddCommand(debugCmd, snapshotCmd, bugReportCmd)
}

