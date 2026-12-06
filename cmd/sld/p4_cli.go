package main

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
)

// --- sld topology ---

var topologyCmd = &cobra.Command{
	Use:   "topology",
	Short: "Show the live service dependency topology across projects, DBs, caches, and OTel traces",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		var res struct {
			Summary struct {
				TotalNodes     int `json:"total_nodes"`
				RunningNodes   int `json:"running_nodes"`
				TotalEdges     int `json:"total_edges"`
				Projects       int `json:"projects"`
				SharedServices int `json:"shared_services"`
				OtelEdges      int `json:"otel_edges"`
			} `json:"summary"`
			Nodes []struct {
				ID     string `json:"id"`
				Kind   string `json:"kind"`
				Label  string `json:"label"`
				Status string `json:"status"`
			} `json:"nodes"`
			Edges []struct {
				Source string `json:"source"`
				Target string `json:"target"`
				Label  string `json:"label"`
				Kind   string `json:"kind"`
			} `json:"edges"`
		}
		if err := newAPIClient().do(http.MethodGet, "/api/v2/topology", nil, &res); err != nil {
			return err
		}
		fmt.Printf("SLD Live Service Topology: %d node(s) (%d running) · %d edge(s) · %d project(s) · %d OTel edge(s)\n\n",
			res.Summary.TotalNodes, res.Summary.RunningNodes, res.Summary.TotalEdges, res.Summary.Projects, res.Summary.OtelEdges)

		labels := map[string]string{}
		for _, n := range res.Nodes {
			labels[n.ID] = n.Label
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "SOURCE\tTARGET\tKIND\tLABEL")
		for _, e := range res.Edges {
			src := labels[e.Source]
			if src == "" {
				src = e.Source
			}
			dst := labels[e.Target]
			if dst == "" {
				dst = e.Target
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", src, dst, e.Kind, e.Label)
		}
		return tw.Flush()
	},
}

// --- sld security-scan ---

var (
	secProjectFlag string
	secOnlineFlag  bool
)

var securityScanCmd = &cobra.Command{
	Use:     "security-scan",
	Aliases: []string{"sec", "radar"},
	Short:   "Audit projects for leaked secrets, EOL/privileged containers, and lockfile CVEs",
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		client := newAPIClient()
		client.http.Timeout = 30 * time.Second
		q := url.Values{}
		if secOnlineFlag {
			q.Set("online", "1")
		}
		if strings.TrimSpace(secProjectFlag) != "" {
			pid, _, err := resolveProjectID(client, secProjectFlag)
			if err != nil {
				return err
			}
			q.Set("project", pid)
		}
		path := "/api/v2/security/radar"
		if enc := q.Encode(); enc != "" {
			path += "?" + enc
		}
		var res struct {
			OSVWarning string `json:"osv_warning"`
			Summary    struct {
				Score           int `json:"score"`
				Critical        int `json:"critical"`
				High            int `json:"high"`
				Medium          int `json:"medium"`
				Low             int `json:"low"`
				ProjectsScanned int `json:"projects_scanned"`
				PackagesScanned int `json:"packages_scanned"`
			} `json:"summary"`
			Findings []struct {
				Severity    string `json:"severity"`
				Category    string `json:"category"`
				ProjectName string `json:"project_name"`
				Target      string `json:"target"`
				Title       string `json:"title"`
				CVE         string `json:"cve"`
			} `json:"findings"`
		}
		if err := client.do(http.MethodGet, path, nil, &res); err != nil {
			return err
		}
		fmt.Printf("SLD Security Radar Score: %d/100 (critical=%d, high=%d, medium=%d, low=%d · %d project(s), %d package(s))\n",
			res.Summary.Score, res.Summary.Critical, res.Summary.High, res.Summary.Medium, res.Summary.Low,
			res.Summary.ProjectsScanned, res.Summary.PackagesScanned)
		if res.OSVWarning != "" {
			fmt.Printf("⚠️  %s\n", res.OSVWarning)
		}
		if len(res.Findings) == 0 {
			fmt.Println("✅ No security findings detected.")
			return nil
		}
		fmt.Println()
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "SEVERITY\tCATEGORY\tPROJECT\tTARGET\tTITLE")
		for _, f := range res.Findings {
			title := f.Title
			if f.CVE != "" {
				title = "[" + f.CVE + "] " + title
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", strings.ToUpper(f.Severity), f.Category, f.ProjectName, f.Target, title)
		}
		_ = tw.Flush()
		if res.Summary.Critical > 0 {
			return fmt.Errorf("%d critical security finding(s) detected", res.Summary.Critical)
		}
		return nil
	},
}

func init() {
	securityScanCmd.Flags().StringVarP(&secProjectFlag, "project", "p", "", "Scan a single project by name or ID")
	securityScanCmd.Flags().BoolVar(&secOnlineFlag, "online", false, "Also query OSV.dev batch API for live lockfile CVEs")

	rootCmd.AddCommand(topologyCmd, securityScanCmd)
}

