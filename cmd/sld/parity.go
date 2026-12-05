package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
)

// apiClient talks to a running `sld serve` control plane using SLD_URL
// (default http://127.0.0.1:2025) and SLD_TOKEN (optional bearer token).
type apiClient struct {
	baseURL string
	token   string
	http    *http.Client
}

func newAPIClient() *apiClient {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("SLD_URL")), "/")
	if base == "" {
		base = strings.TrimRight(strings.TrimSpace(os.Getenv("SLD_DASHBOARD_URL")), "/")
	}
	if base == "" {
		base = "http://127.0.0.1:2025"
	}
	return &apiClient{
		baseURL: base,
		token:   strings.TrimSpace(os.Getenv("SLD_TOKEN")),
		http:    &http.Client{Timeout: 30 * time.Second},
	}
}

func (c *apiClient) do(method, path string, reqBody, out any) error {
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.baseURL+path, bodyReader)
	if err != nil {
		return err
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("could not reach SLD control plane at %s: %w", c.baseURL, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return fmt.Errorf("unauthorized at %s — export SLD_TOKEN=<admin-token> (run `sld token` to issue one)", c.baseURL)
	}
	if resp.StatusCode >= 400 {
		var apiErr struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &apiErr) == nil && apiErr.Error != "" {
			return errors.New(apiErr.Error)
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func formatHumanBytes(b int64) string {
	if b <= 0 {
		return "0 B"
	}
	units := []string{"B", "KB", "MB", "GB", "TB"}
	val := float64(b)
	i := 0
	for val >= 1024 && i < len(units)-1 {
		val /= 1024
		i++
	}
	if i == 0 || val >= 100 {
		return fmt.Sprintf("%.0f %s", val, units[i])
	}
	return fmt.Sprintf("%.1f %s", val, units[i])
}

// --- sld disk ---

var (
	diskPrune        bool
	diskPruneImages  bool
	diskPruneCache   bool
	diskPruneStopped bool
)

var diskCmd = &cobra.Command{
	Use:   "disk",
	Short: "Show Docker disk usage and safely reclaim space (never prunes volumes)",
	RunE: func(cmd *cobra.Command, args []string) error {
		eng, err := docker.NewDockerEngine()
		if err != nil {
			return fmt.Errorf("cannot connect to Docker: %w", err)
		}
		ctx := context.Background()
		if diskPrune {
			opts := docker.PruneOptions{
				DanglingImages:    diskPruneImages,
				BuildCache:        diskPruneCache,
				StoppedContainers: diskPruneStopped,
			}
			if !opts.DanglingImages && !opts.BuildCache && !opts.StoppedContainers {
				opts.DanglingImages = true
				opts.BuildCache = true
			}
			res, err := eng.PruneSafe(ctx, opts)
			if err != nil {
				return err
			}
			fmt.Printf("Reclaimed %s (images: %d, build cache: %d, stopped SLD containers: %d)\n\n",
				formatHumanBytes(int64(res.TotalReclaimed)), res.ImagesDeleted, res.BuildCacheDeleted, res.ContainersDeleted)
		}
		du, err := eng.DiskUsage(ctx)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "CATEGORY\tACTIVE/TOTAL\tSIZE\tRECLAIMABLE")
		fmt.Fprintf(tw, "Images\t%d/%d\t%s\t%s\n", du.Images.ActiveCount, du.Images.TotalCount, formatHumanBytes(du.Images.TotalBytes), formatHumanBytes(du.Images.ReclaimableBytes))
		fmt.Fprintf(tw, "Build Cache\t%d/%d\t%s\t%s\n", du.BuildCache.ActiveCount, du.BuildCache.TotalCount, formatHumanBytes(du.BuildCache.TotalBytes), formatHumanBytes(du.BuildCache.ReclaimableBytes))
		fmt.Fprintf(tw, "Containers\t%d/%d\t%s\t%s (SLD stopped)\n", du.Containers.ActiveCount, du.Containers.TotalCount, formatHumanBytes(du.Containers.TotalBytes), formatHumanBytes(du.Containers.ReclaimableBytes))
		fmt.Fprintf(tw, "Volumes\t%d/%d\t%s\tprotected\n", du.Volumes.ActiveCount, du.Volumes.TotalCount, formatHumanBytes(du.Volumes.TotalBytes))
		_ = tw.Flush()
		fmt.Printf("\nTotal: %s | Safe reclaimable: %s\n", formatHumanBytes(du.TotalBytes), formatHumanBytes(du.Reclaimable))
		return nil
	},
}

// --- sld plugins ---

var pluginsCmd = &cobra.Command{
	Use:   "plugins",
	Short: "List or toggle shared SLD plugins (redis, mailpit, postgres, minio, meilisearch, rabbitmq, soketi)",
	RunE: func(cmd *cobra.Command, args []string) error {
		var list []struct {
			ID     string `json:"id"`
			Name   string `json:"name"`
			Status string `json:"status"`
			Host   string `json:"host"`
			UIURL  string `json:"ui_url"`
		}
		if err := newAPIClient().do(http.MethodGet, "/api/plugins", nil, &list); err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "PLUGIN\tSTATUS\tHOST\tUI")
		for _, p := range list {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", p.ID, p.Status, p.Host, p.UIURL)
		}
		return tw.Flush()
	},
}

var pluginsStartCmd = &cobra.Command{
	Use:   "start <plugin-id>",
	Short: "Install (if needed) and start a shared plugin",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := newAPIClient().do(http.MethodPost, "/api/plugins/toggle", map[string]any{"id": args[0], "enabled": true}, nil); err != nil {
			return err
		}
		fmt.Printf("✅ Plugin %s started\n", args[0])
		return nil
	},
}

var pluginsStopCmd = &cobra.Command{
	Use:   "stop <plugin-id>",
	Short: "Stop a shared plugin",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := newAPIClient().do(http.MethodPost, "/api/plugins/toggle", map[string]any{"id": args[0], "enabled": false}, nil); err != nil {
			return err
		}
		fmt.Printf("⏹ Plugin %s stopped\n", args[0])
		return nil
	},
}

var pluginsEnvCmd = &cobra.Command{
	Use:   "env <plugin-id>",
	Short: "Print the .env snippet for a shared plugin",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		var list []struct {
			ID  string `json:"id"`
			Env string `json:"env"`
		}
		if err := newAPIClient().do(http.MethodGet, "/api/plugins", nil, &list); err != nil {
			return err
		}
		for _, p := range list {
			if p.ID == args[0] {
				fmt.Print(p.Env)
				return nil
			}
		}
		return fmt.Errorf("unknown plugin %q", args[0])
	},
}

// --- sld workers ---

var workersCmd = &cobra.Command{
	Use:   "workers [project-dir]",
	Short: "List background workers configured in a project's .sld/config.yaml",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		dir := "."
		if len(args) == 1 {
			dir = args[0]
		}
		abs, err := filepath.Abs(dir)
		if err != nil {
			return err
		}
		cfg, err := config.LoadFromFile(abs)
		if err != nil {
			return err
		}
		if len(cfg.Workers) == 0 {
			fmt.Println("No workers declared in .sld/config.yaml")
			return nil
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "WORKER\tAPP\tAUTOSTART\tCOMMAND")
		for _, wk := range cfg.Workers {
			app := wk.App
			if app == "" && cfg.PrimaryApp() != nil {
				app = cfg.PrimaryApp().Name
			}
			fmt.Fprintf(tw, "%s\t%s\t%t\t%s\n", wk.Name, app, wk.Enabled(), wk.Command)
		}
		return tw.Flush()
	},
}

// --- sld mail ---

var mailLimit int

var mailCmd = &cobra.Command{
	Use:   "mail",
	Short: "Show caught outgoing emails in the SLD Mailpit inbox",
	RunE: func(cmd *cobra.Command, args []string) error {
		var resp struct {
			Available bool `json:"available"`
			Total     int  `json:"total"`
			Unread    int  `json:"unread"`
			Messages  []struct {
				ID      string `json:"ID"`
				Read    bool   `json:"Read"`
				Subject string `json:"Subject"`
				From    struct {
					Address string `json:"Address"`
				} `json:"From"`
				Created string `json:"Created"`
			} `json:"messages"`
		}
		path := fmt.Sprintf("/api/v2/mail/messages?limit=%d", max(1, mailLimit))
		if err := newAPIClient().do(http.MethodGet, path, nil, &resp); err != nil {
			return err
		}
		if !resp.Available {
			fmt.Println("Mailpit is not running (enable it with `sld plugins start mailpit`).")
			return nil
		}
		fmt.Printf("Inbox: %d total (%d unread)\n", resp.Total, resp.Unread)
		if len(resp.Messages) == 0 {
			return nil
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "STATUS\tFROM\tSUBJECT\tCREATED")
		for _, m := range resp.Messages {
			st := "read"
			if !m.Read {
				st = "NEW"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", st, m.From.Address, m.Subject, m.Created)
		}
		return tw.Flush()
	},
}

// --- sld sleep ---

var sleepCmd = &cobra.Command{
	Use:   "sleep [minutes|off]",
	Short: "Show or set the idle auto-sleep timeout on the SLD control plane",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		client := newAPIClient()
		var st struct {
			AutoSleepMinutes int  `json:"auto_sleep_minutes"`
			TrafficWatch     bool `json:"traffic_watch"`
		}
		if len(args) == 0 {
			if err := client.do(http.MethodGet, "/api/v2/settings", nil, &st); err != nil {
				return err
			}
			if st.AutoSleepMinutes <= 0 {
				fmt.Println("Auto-sleep: off")
			} else {
				fmt.Printf("Auto-sleep: %d minutes (router traffic watch: %t)\n", st.AutoSleepMinutes, st.TrafficWatch)
			}
			return nil
		}
		arg := strings.ToLower(strings.TrimSpace(args[0]))
		mins := 0
		if arg != "off" && arg != "0" {
			n, err := strconv.Atoi(arg)
			if err != nil || n < 5 || n > 1440 {
				return errors.New("pass 'off' or a number of minutes between 5 and 1440 (e.g. `sld sleep 30`)")
			}
			mins = n
		}
		if err := client.do(http.MethodPut, "/api/v2/settings", map[string]any{"auto_sleep_minutes": mins}, &st); err != nil {
			return err
		}
		if st.AutoSleepMinutes <= 0 {
			fmt.Println("✅ Auto-sleep turned off")
		} else {
			fmt.Printf("✅ Auto-sleep set to %d minutes\n", st.AutoSleepMinutes)
		}
		return nil
	},
}

// --- sld ports ---

var portsCmd = &cobra.Command{
	Use:   "ports",
	Short: "Show all published host ports across running Docker containers",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		var resp struct {
			Ports []struct {
				HostIP        string `json:"host_ip"`
				HostPort      uint16 `json:"host_port"`
				ContainerPort uint16 `json:"container_port"`
				Protocol      string `json:"protocol"`
				Container     string `json:"container"`
				Project       string `json:"project"`
				SLDManaged    bool   `json:"sld_managed"`
				Conflict      bool   `json:"conflict"`
			} `json:"ports"`
		}
		if err := newAPIClient().do(http.MethodGet, "/api/v2/system/ports", nil, &resp); err != nil {
			return err
		}
		if len(resp.Ports) == 0 {
			fmt.Println("No published container ports.")
			return nil
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "HOST PORT\tCONTAINER\tTARGET\tOWNER\tSTATUS")
		for _, p := range resp.Ports {
			owner := "external"
			if p.Project != "" {
				owner = p.Project
			} else if p.SLDManaged {
				owner = "sld"
			}
			st := "ok"
			if p.Conflict {
				st = "CONFLICT"
			}
			fmt.Fprintf(tw, "%s:%d/%s\t%s\t%d\t%s\t%s\n", p.HostIP, p.HostPort, p.Protocol, p.Container, p.ContainerPort, owner, st)
		}
		return tw.Flush()
	},
}

// --- sld wake ---

var wakeCmd = &cobra.Command{
	Use:   "wake [on|off]",
	Short: "Show or toggle Auto-Wake on HTTP request for stopped projects",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		client := newAPIClient()
		var st struct {
			AutoWake bool `json:"auto_wake"`
		}
		if len(args) == 0 {
			if err := client.do(http.MethodGet, "/api/v2/settings", nil, &st); err != nil {
				return err
			}
			if st.AutoWake {
				fmt.Println("Auto-wake: on")
			} else {
				fmt.Println("Auto-wake: off")
			}
			return nil
		}
		var on bool
		switch strings.ToLower(strings.TrimSpace(args[0])) {
		case "on", "true", "1", "enable":
			on = true
		case "off", "false", "0", "disable":
			on = false
		default:
			return errors.New("pass 'on' or 'off' (e.g. `sld wake on`)")
		}
		if err := client.do(http.MethodPut, "/api/v2/settings", map[string]any{"auto_wake": on}, &st); err != nil {
			return err
		}
		if st.AutoWake {
			fmt.Println("✅ Auto-wake enabled")
		} else {
			fmt.Println("✅ Auto-wake disabled")
		}
		return nil
	},
}

// --- sld schedules ---

var schedulesCmd = &cobra.Command{
	Use:   "schedules",
	Short: "List or trigger scheduled jobs and auto-maintenance tasks",
	RunE: func(cmd *cobra.Command, args []string) error {
		var list []struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			Enabled     bool   `json:"enabled"`
			Cron        string `json:"cron"`
			Kind        string `json:"kind"`
			LastStatus  string `json:"last_status"`
			LastSummary string `json:"last_summary"`
		}
		if err := newAPIClient().do(http.MethodGet, "/api/v2/schedules", nil, &list); err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Println("No scheduled jobs configured.")
			return nil
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME\tCRON\tKIND\tENABLED\tLAST STATUS")
		for _, sc := range list {
			st := sc.LastStatus
			if st == "" {
				st = "never"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%t\t%s\n", sc.ID, sc.Name, sc.Cron, sc.Kind, sc.Enabled, st)
		}
		return tw.Flush()
	},
}

var schedulesRunCmd = &cobra.Command{
	Use:   "run <schedule-id>",
	Short: "Trigger a scheduled job immediately",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		var sc struct {
			Name       string `json:"name"`
			LastStatus string `json:"last_status"`
		}
		if err := newAPIClient().do(http.MethodPost, "/api/v2/schedules/"+url.PathEscape(args[0])+"/run", nil, &sc); err != nil {
			return err
		}
		fmt.Printf("🚀 Triggered schedule %q (%s)\n", sc.Name, sc.LastStatus)
		return nil
	},
}

// --- sld profile ---

var profileCmd = &cobra.Command{
	Use:   "profile",
	Short: "List, save, or switch multi-project workspace profiles",
	RunE: func(cmd *cobra.Command, args []string) error {
		var resp struct {
			ActiveID string `json:"active_id"`
			Profiles []struct {
				ID         string   `json:"id"`
				Name       string   `json:"name"`
				Projects   []string `json:"projects"`
				Plugins    []string `json:"plugins"`
				StopOthers bool     `json:"stop_others"`
			} `json:"profiles"`
		}
		if err := newAPIClient().do(http.MethodGet, "/api/v2/profiles", nil, &resp); err != nil {
			return err
		}
		if len(resp.Profiles) == 0 {
			fmt.Println("No workspace profiles yet. Save your current running stack with: sld profile save <name>")
			return nil
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "ACTIVE\tID\tNAME\tPROJECTS\tPLUGINS\tSTOP OTHERS")
		for _, p := range resp.Profiles {
			mark := ""
			if p.ID == resp.ActiveID {
				mark = "*"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d\t%t\n", mark, p.ID, p.Name, len(p.Projects), len(p.Plugins), p.StopOthers)
		}
		return tw.Flush()
	},
}

var profileSaveCmd = &cobra.Command{
	Use:   "save <name>",
	Short: "Capture all currently running projects and shared plugins as a profile",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		var saved struct {
			ID       string   `json:"id"`
			Name     string   `json:"name"`
			Projects []string `json:"projects"`
			Plugins  []string `json:"plugins"`
		}
		if err := newAPIClient().do(http.MethodPost, "/api/v2/profiles", map[string]any{
			"name":            args[0],
			"capture_running": true,
			"stop_others":     true,
		}, &saved); err != nil {
			return err
		}
		fmt.Printf("✅ Saved profile %q (%s): %d project(s), %d plugin(s)\n", saved.Name, saved.ID, len(saved.Projects), len(saved.Plugins))
		return nil
	},
}

var profileUpCmd = &cobra.Command{
	Use:   "up <name-or-id>",
	Short: "Activate a saved workspace profile",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		client := newAPIClient()
		var job struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Error  string `json:"error"`
			Output string `json:"output"`
		}
		if err := client.do(http.MethodPost, "/api/v2/profiles/"+url.PathEscape(args[0])+"/activate", map[string]any{}, &job); err != nil {
			return err
		}
		fmt.Printf("Switching profile (job %s)…\n", job.ID)
		offset := 0
		for {
			var snap struct {
				Status string `json:"status"`
				Error  string `json:"error"`
				Output string `json:"output"`
				Offset int    `json:"offset"`
			}
			if err := client.do(http.MethodGet, fmt.Sprintf("/api/v2/jobs/%s?offset=%d", job.ID, offset), nil, &snap); err != nil {
				return err
			}
			if snap.Output != "" {
				fmt.Print(snap.Output)
			}
			offset = snap.Offset
			if snap.Status == "succeeded" {
				return nil
			}
			if snap.Status == "failed" {
				return errors.New(snap.Error)
			}
			time.Sleep(500 * time.Millisecond)
		}
	},
}

func init() {
	diskCmd.Flags().BoolVar(&diskPrune, "prune", false, "Safely reclaim space (defaults to dangling images + build cache)")
	diskCmd.Flags().BoolVar(&diskPruneImages, "dangling", false, "Prune dangling images (with --prune)")
	diskCmd.Flags().BoolVar(&diskPruneCache, "build-cache", false, "Prune unused build cache (with --prune)")
	diskCmd.Flags().BoolVar(&diskPruneStopped, "stopped-sld", false, "Prune stopped SLD-managed containers (with --prune)")

	pluginsCmd.AddCommand(pluginsStartCmd, pluginsStopCmd, pluginsEnvCmd)
	mailCmd.Flags().IntVar(&mailLimit, "limit", 20, "Maximum number of messages to display")
	schedulesCmd.AddCommand(schedulesRunCmd)
	profileCmd.AddCommand(profileSaveCmd, profileUpCmd)

	rootCmd.AddCommand(diskCmd, pluginsCmd, workersCmd, mailCmd, sleepCmd, portsCmd, wakeCmd, schedulesCmd, profileCmd)
}

