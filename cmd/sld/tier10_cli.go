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

// --- sld team <export|validate|apply> ---

var (
	teamOutFile      string
	teamDryRun       bool
	teamNoPlugins    bool
	teamNoClone      bool
	teamNoEnv        bool
	teamNoAutostart  bool
	teamVaultKey     string
)

var teamCmd = &cobra.Command{
	Use:   "team",
	Short: "Export, validate, and apply declarative sld.team.yaml onboarding manifests",
}

var teamExportCmd = &cobra.Command{
	Use:   "export",
	Short: "Export the current workspace, plugins, and projects as sld.team.yaml",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		var res struct {
			Filename string `json:"filename"`
			YAML     string `json:"yaml"`
		}
		if err := newAPIClient().do(http.MethodGet, "/api/v2/team/manifest", nil, &res); err != nil {
			return err
		}
		if teamOutFile != "" {
			if err := os.WriteFile(teamOutFile, []byte(res.YAML), 0o644); err != nil {
				return err
			}
			fmt.Printf("✅ Exported team manifest to %s\n", teamOutFile)
			return nil
		}
		fmt.Print(res.YAML)
		return nil
	},
}

var teamValidateCmd = &cobra.Command{
	Use:   "validate [file]",
	Short: "Validate sld.team.yaml and print a live preflight plan against this machine",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		path := "sld.team.yaml"
		if len(args) == 1 {
			path = args[0]
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var res struct {
			Valid    bool     `json:"valid"`
			Errors   []string `json:"errors"`
			Warnings []string `json:"warnings"`
			Plugins  []struct {
				ID     string `json:"id"`
				Status string `json:"status"`
				Action string `json:"action"`
				Detail string `json:"detail"`
			} `json:"plugins"`
			Projects []struct {
				Name   string `json:"name"`
				Folder string `json:"folder"`
				Status string `json:"status"`
				Action string `json:"action"`
				Detail string `json:"detail"`
			} `json:"projects"`
			Summary struct {
				Ready         int `json:"ready"`
				ActionsNeeded int `json:"actions_needed"`
				Warnings      int `json:"warnings"`
			} `json:"summary"`
		}
		if err := newAPIClient().do(http.MethodPost, "/api/v2/team/validate", map[string]any{"yaml": string(raw)}, &res); err != nil {
			return err
		}
		if !res.Valid {
			fmt.Printf("❌ %s is invalid:\n", path)
			for _, e := range res.Errors {
				fmt.Printf("  • %s\n", e)
			}
			return fmt.Errorf("manifest validation failed")
		}
		fmt.Printf("✅ %s is valid (%d ready, %d action(s) needed, %d warning(s))\n",
			path, res.Summary.Ready, res.Summary.ActionsNeeded, res.Summary.Warnings)
		if len(res.Plugins) > 0 {
			fmt.Println("\nPlugins:")
			tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "  PLUGIN\tSTATUS\tACTION\tDETAIL")
			for _, p := range res.Plugins {
				fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", p.ID, p.Status, p.Action, p.Detail)
			}
			_ = tw.Flush()
		}
		if len(res.Projects) > 0 {
			fmt.Println("\nProjects:")
			tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "  FOLDER\tSTATUS\tACTION\tDETAIL")
			for _, pr := range res.Projects {
				fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", pr.Folder, pr.Status, pr.Action, pr.Detail)
			}
			_ = tw.Flush()
		}
		for _, w := range res.Warnings {
			fmt.Printf("  ⚠️  %s\n", w)
		}
		return nil
	},
}

var teamApplyCmd = &cobra.Command{
	Use:   "apply [file]",
	Short: "Idempotently apply sld.team.yaml (install plugins, clone repos, seed .env defaults)",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		path := "sld.team.yaml"
		if len(args) == 1 {
			path = args[0]
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		client := newAPIClient()
		client.http.Timeout = 5 * time.Minute
		var res struct {
			DryRun  bool `json:"dry_run"`
			Applied int  `json:"applied"`
			Skipped int  `json:"skipped"`
			Failed  int  `json:"failed"`
			Steps   []struct {
				Kind   string `json:"kind"`
				Target string `json:"target"`
				Status string `json:"status"`
				Detail string `json:"detail"`
			} `json:"steps"`
		}
		payload := map[string]any{
			"yaml":               string(raw),
			"dry_run":            teamDryRun,
			"install_plugins":    !teamNoPlugins,
			"clone_missing":      !teamNoClone,
			"apply_env_defaults": !teamNoEnv,
			"apply_autostart":    !teamNoAutostart,
		}
		vk := strings.TrimSpace(teamVaultKey)
		if vk == "" {
			vk = strings.TrimSpace(os.Getenv("SLD_VAULT_KEY"))
		}
		if vk != "" {
			payload["vault_passphrase"] = vk
			payload["unseal_vaults"] = true
		}
		if err := client.do(http.MethodPost, "/api/v2/team/apply", payload, &res); err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "KIND\tTARGET\tSTATUS\tDETAIL")
		for _, s := range res.Steps {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", s.Kind, s.Target, s.Status, s.Detail)
		}
		_ = tw.Flush()
		if res.DryRun {
			fmt.Printf("\nDry-run complete (%d step(s) previewed).\n", len(res.Steps))
		} else {
			fmt.Printf("\nApply complete: %d applied, %d skipped, %d failed.\n", res.Applied, res.Skipped, res.Failed)
		}
		if res.Failed > 0 {
			return fmt.Errorf("%d step(s) failed", res.Failed)
		}
		return nil
	},
}

// --- sld failed-jobs [list|retry|flush] ---

var (
	failedJobsSource string
	failedJobsQuery  string
	failedJobsRef    string
)

var failedJobsCmd = &cobra.Command{
	Use:     "failed-jobs <project>",
	Aliases: []string{"dlq"},
	Short:   "Inspect, retry, and flush failed jobs & dead-letter queues for a project",
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return listFailedJobsCLI(args[0])
	},
}

var failedJobsListCmd = &cobra.Command{
	Use:   "list <project>",
	Short: "List failed jobs across SQL, Redis, and RabbitMQ DLQs",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return listFailedJobsCLI(args[0])
	},
}

func listFailedJobsCLI(projectRef string) error {
	client := newAPIClient()
	pid, pname, err := resolveProjectID(client, projectRef)
	if err != nil {
		return err
	}
	q := url.Values{}
	if failedJobsSource != "" {
		q.Set("source", failedJobsSource)
	}
	if failedJobsQuery != "" {
		q.Set("q", failedJobsQuery)
	}
	path := "/api/v2/projects/" + url.PathEscape(pid) + "/failed-jobs"
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var resp struct {
		Jobs []struct {
			ID        string `json:"id"`
			UUID      string `json:"uuid"`
			Source    string `json:"source"`
			Queue     string `json:"queue"`
			JobName   string `json:"job_name"`
			Exception string `json:"exception"`
			FailedAt  string `json:"failed_at"`
		} `json:"jobs"`
	}
	if err := client.do(http.MethodGet, path, nil, &resp); err != nil {
		return err
	}
	if len(resp.Jobs) == 0 {
		fmt.Printf("No failed jobs found for %s.\n", pname)
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "SOURCE\tID\tQUEUE\tJOB\tFAILED AT\tERROR")
	for _, j := range resp.Jobs {
		firstLine := strings.SplitN(strings.TrimSpace(j.Exception), "\n", 2)[0]
		if len(firstLine) > 70 {
			firstLine = firstLine[:70] + "…"
		}
		idDisp := j.ID
		if j.UUID != "" && len(j.UUID) >= 8 {
			idDisp = j.ID + " (" + j.UUID[:8] + ")"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", j.Source, idDisp, j.Queue, j.JobName, j.FailedAt, firstLine)
	}
	return tw.Flush()
}

var failedJobsRetryCmd = &cobra.Command{
	Use:   "retry <project> <id|uuid|all>",
	Short: "Retry one or all failed jobs for a project",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		client := newAPIClient()
		pid, pname, err := resolveProjectID(client, args[0])
		if err != nil {
			return err
		}
		target := strings.TrimSpace(args[1])
		src := failedJobsSource
		if src == "" {
			src = "sql"
		}
		payload := map[string]any{"source": src, "source_ref": failedJobsRef}
		if strings.EqualFold(target, "all") {
			payload["all"] = true
		} else if strings.Contains(target, "-") && len(target) >= 32 {
			payload["uuid"] = target
		} else {
			payload["id"] = target
		}
		var res struct {
			OK     bool   `json:"ok"`
			Output string `json:"output"`
		}
		if err := client.do(http.MethodPost, "/api/v2/projects/"+url.PathEscape(pid)+"/failed-jobs/retry", payload, &res); err != nil {
			return err
		}
		if res.Output != "" {
			fmt.Println(res.Output)
		} else {
			fmt.Printf("✅ Requeued %s in %s\n", target, pname)
		}
		return nil
	},
}

var failedJobsForgetCmd = &cobra.Command{
	Use:   "forget <project> <id|uuid>",
	Short: "Delete a single failed job from SQL or Redis",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		client := newAPIClient()
		pid, pname, err := resolveProjectID(client, args[0])
		if err != nil {
			return err
		}
		target := strings.TrimSpace(args[1])
		src := failedJobsSource
		if src == "" {
			src = "sql"
		}
		payload := map[string]any{"source": src, "source_ref": failedJobsRef}
		if src == "sql" && strings.Contains(target, "-") && len(target) >= 32 {
			payload["uuid"] = target
		} else {
			payload["id"] = target
		}
		if err := client.do(http.MethodPost, "/api/v2/projects/"+url.PathEscape(pid)+"/failed-jobs/forget", payload, nil); err != nil {
			return err
		}
		fmt.Printf("✅ Deleted failed job %s from %s (%s)\n", target, pname, src)
		return nil
	},
}

var failedJobsFlushCmd = &cobra.Command{
	Use:   "flush <project>",
	Short: "Flush all failed jobs from a source (default: sql)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		client := newAPIClient()
		pid, pname, err := resolveProjectID(client, args[0])
		if err != nil {
			return err
		}
		src := failedJobsSource
		if src == "" {
			src = "sql"
		}
		payload := map[string]any{"source": src, "source_ref": failedJobsRef}
		if err := client.do(http.MethodPost, "/api/v2/projects/"+url.PathEscape(pid)+"/failed-jobs/flush", payload, nil); err != nil {
			return err
		}
		fmt.Printf("✅ Flushed %s failed jobs for %s\n", src, pname)
		return nil
	},
}

func init() {
	teamExportCmd.Flags().StringVarP(&teamOutFile, "out", "o", "", "Write YAML to file instead of stdout")
	teamApplyCmd.Flags().BoolVar(&teamDryRun, "dry-run", false, "Preview actions without applying changes")
	teamApplyCmd.Flags().BoolVar(&teamNoPlugins, "no-plugins", false, "Skip installing/starting plugins")
	teamApplyCmd.Flags().BoolVar(&teamNoClone, "no-clone", false, "Skip cloning missing Git repositories")
	teamApplyCmd.Flags().BoolVar(&teamNoEnv, "no-env", false, "Skip seeding missing .env defaults")
	teamApplyCmd.Flags().BoolVar(&teamNoAutostart, "no-autostart", false, "Skip applying project autostart flags")
	teamApplyCmd.Flags().StringVar(&teamVaultKey, "vault-key", "", "Optional team vault passphrase (or set SLD_VAULT_KEY) to unseal .sld/vault.enc files")
	teamCmd.AddCommand(teamExportCmd, teamValidateCmd, teamApplyCmd)

	failedJobsCmd.PersistentFlags().StringVar(&failedJobsSource, "source", "", "Filter/target source (sql|redis|rabbitmq)")
	failedJobsCmd.PersistentFlags().StringVar(&failedJobsRef, "ref", "", "Target source_ref (required for redis/rabbitmq flush or retry)")
	failedJobsCmd.Flags().StringVarP(&failedJobsQuery, "query", "q", "", "Search text across queue, job name, payload, and exception")
	failedJobsListCmd.Flags().StringVarP(&failedJobsQuery, "query", "q", "", "Search text across queue, job name, payload, and exception")
	failedJobsCmd.AddCommand(failedJobsListCmd, failedJobsRetryCmd, failedJobsForgetCmd, failedJobsFlushCmd)

	rootCmd.AddCommand(teamCmd, failedJobsCmd)
}

