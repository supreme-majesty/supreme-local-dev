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

// --- sld vault <keygen|status|seal|unseal> ---

var (
	vaultKeyFlag       string
	vaultIncludeAll    bool
	vaultPreviewFlag   bool
	vaultOverwriteFlag bool
)

func resolveVaultKey(flagVal string) (string, error) {
	k := strings.TrimSpace(flagVal)
	if k == "" {
		k = strings.TrimSpace(os.Getenv("SLD_VAULT_KEY"))
	}
	if k == "" {
		return "", fmt.Errorf("vault key required: pass --key or set SLD_VAULT_KEY")
	}
	return k, nil
}

var vaultCmd = &cobra.Command{
	Use:   "vault",
	Short: "Encrypt and unseal Git-safe .sld/vault.enc team environment secrets (AES-256-GCM)",
}

var vaultKeygenCmd = &cobra.Command{
	Use:   "keygen",
	Short: "Generate a cryptographically random team vault key (never stored by SLD)",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		var res struct {
			Key string `json:"key"`
		}
		if err := newAPIClient().do(http.MethodPost, "/api/v2/vault/keygen", nil, &res); err != nil {
			return err
		}
		fmt.Println(res.Key)
		return nil
	},
}

var vaultStatusCmd = &cobra.Command{
	Use:   "status <project>",
	Short: "Inspect .sld/vault.enc metadata and encrypted key names for a project",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		client := newAPIClient()
		pid, pname, err := resolveProjectID(client, args[0])
		if err != nil {
			return err
		}
		var st struct {
			Exists    bool      `json:"exists"`
			Path      string    `json:"path"`
			Cipher    string    `json:"cipher"`
			KDF       string    `json:"kdf"`
			KeyCount  int       `json:"key_count"`
			KeyNames  []string  `json:"key_names"`
			UpdatedAt time.Time `json:"updated_at"`
		}
		if err := client.do(http.MethodGet, "/api/v2/projects/"+url.PathEscape(pid)+"/vault", nil, &st); err != nil {
			return err
		}
		if !st.Exists {
			fmt.Printf("No encrypted vault (.sld/vault.enc) found for %s.\n", pname)
			return nil
		}
		fmt.Printf("Vault for %s (%s): %d key(s) · %s / %s · updated %s\n",
			pname, st.Path, st.KeyCount, st.Cipher, st.KDF, st.UpdatedAt.Local().Format("2006-01-02 15:04"))
		for _, k := range st.KeyNames {
			fmt.Printf("  • %s\n", k)
		}
		return nil
	},
}

var vaultSealCmd = &cobra.Command{
	Use:   "seal <project>",
	Short: "Encrypt .env secrets into committable .sld/vault.enc",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		key, err := resolveVaultKey(vaultKeyFlag)
		if err != nil {
			return err
		}
		client := newAPIClient()
		pid, pname, err := resolveProjectID(client, args[0])
		if err != nil {
			return err
		}
		var st struct {
			KeyCount int      `json:"key_count"`
			KeyNames []string `json:"key_names"`
		}
		payload := map[string]any{
			"passphrase":  key,
			"include_all": vaultIncludeAll,
		}
		if err := client.do(http.MethodPost, "/api/v2/projects/"+url.PathEscape(pid)+"/vault/seal", payload, &st); err != nil {
			return err
		}
		fmt.Printf("✅ Sealed %d key(s) into %s/.sld/vault.enc (%s)\n", st.KeyCount, pname, strings.Join(st.KeyNames, ", "))
		return nil
	},
}

var vaultUnsealCmd = &cobra.Command{
	Use:   "unseal <project>",
	Short: "Decrypt .sld/vault.enc and merge secrets into .env (or preview with --preview)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		key, err := resolveVaultKey(vaultKeyFlag)
		if err != nil {
			return err
		}
		client := newAPIClient()
		pid, pname, err := resolveProjectID(client, args[0])
		if err != nil {
			return err
		}
		var res struct {
			Applied  bool `json:"applied"`
			KeyCount int  `json:"key_count"`
			Added    int  `json:"added"`
			Updated  int  `json:"updated"`
			Skipped  int  `json:"skipped"`
			Entries  []struct {
				Key          string `json:"key"`
				PresentInEnv bool   `json:"present_in_env"`
				Differs      bool   `json:"differs"`
				MaskedValue  string `json:"masked_value"`
			} `json:"entries"`
		}
		payload := map[string]any{
			"passphrase": key,
			"apply":      !vaultPreviewFlag,
			"overwrite":  vaultOverwriteFlag,
		}
		if err := client.do(http.MethodPost, "/api/v2/projects/"+url.PathEscape(pid)+"/vault/unseal", payload, &res); err != nil {
			return err
		}
		if !res.Applied {
			tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "KEY\tMASKED\tSTATUS")
			for _, e := range res.Entries {
				status := "matches"
				if !e.PresentInEnv {
					status = "missing in .env"
				} else if e.Differs {
					status = "differs"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\n", e.Key, e.MaskedValue, status)
			}
			return tw.Flush()
		}
		fmt.Printf("✅ Unsealed %s/.sld/vault.enc into .env (%d added, %d updated, %d skipped)\n",
			pname, res.Added, res.Updated, res.Skipped)
		return nil
	},
}

// --- sld db-pull <preview|run> ---

var (
	dbPullDSN          string
	dbPullMaxRows      int
	dbPullNoCheckpoint bool
	dbPullNoTruncate   bool
	dbPullExclude      []string
)

func resolveStagingDSN(flagVal string) (string, error) {
	dsn := strings.TrimSpace(flagVal)
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("SLD_STAGING_DSN"))
	}
	if dsn == "" {
		return "", fmt.Errorf("staging DSN required: pass --dsn or set SLD_STAGING_DSN")
	}
	return dsn, nil
}

var dbPullCmd = &cobra.Command{
	Use:   "db-pull",
	Short: "Inspect and stream anonymized staging MySQL/PostgreSQL data into a local project DB",
}

var dbPullPreviewCmd = &cobra.Command{
	Use:   "preview <project>",
	Short: "Connect read-only to staging DB, list tables, and auto-detect PII columns",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		dsn, err := resolveStagingDSN(dbPullDSN)
		if err != nil {
			return err
		}
		client := newAPIClient()
		client.http.Timeout = 30 * time.Second
		pid, pname, err := resolveProjectID(client, args[0])
		if err != nil {
			return err
		}
		var res struct {
			Engine       string `json:"engine"`
			SourceHost   string `json:"source_host"`
			SourceDB     string `json:"source_db"`
			TotalTables  int    `json:"total_tables"`
			TotalPIICols int    `json:"total_pii_columns"`
			Tables       []struct {
				Name       string `json:"name"`
				ApproxRows int64  `json:"approx_rows"`
				PIICount   int    `json:"pii_count"`
				Columns    []struct {
					Name     string `json:"name"`
					Strategy string `json:"strategy"`
				} `json:"columns"`
			} `json:"tables"`
		}
		if err := client.do(http.MethodPost, "/api/v2/projects/"+url.PathEscape(pid)+"/db/pull/preview", map[string]any{"dsn": dsn}, &res); err != nil {
			return err
		}
		fmt.Printf("Staging %s (%s/%s) -> project %s: %d table(s), %d PII column(s)\n\n",
			strings.ToUpper(res.Engine), res.SourceHost, res.SourceDB, pname, res.TotalTables, res.TotalPIICols)
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "TABLE\tAPPROX_ROWS\tPII_COLUMNS")
		for _, t := range res.Tables {
			var pii []string
			for _, c := range t.Columns {
				if c.Strategy != "keep" {
					pii = append(pii, c.Name+":"+c.Strategy)
				}
			}
			piiStr := "—"
			if len(pii) > 0 {
				piiStr = strings.Join(pii, ", ")
			}
			fmt.Fprintf(tw, "%s\t%d\t%s\n", t.Name, t.ApproxRows, piiStr)
		}
		return tw.Flush()
	},
}

var dbPullRunCmd = &cobra.Command{
	Use:   "run <project>",
	Short: "Stream anonymized staging database rows directly into the project's local DB",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		dsn, err := resolveStagingDSN(dbPullDSN)
		if err != nil {
			return err
		}
		client := newAPIClient()
		pid, pname, err := resolveProjectID(client, args[0])
		if err != nil {
			return err
		}
		payload := map[string]any{
			"dsn":                dsn,
			"max_rows_per_table": dbPullMaxRows,
			"take_checkpoint":    !dbPullNoCheckpoint,
			"truncate_first":     !dbPullNoTruncate,
			"exclude_tables":     dbPullExclude,
		}
		var job struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		}
		if err := client.do(http.MethodPost, "/api/v2/projects/"+url.PathEscape(pid)+"/db/pull", payload, &job); err != nil {
			return err
		}
		fmt.Printf("🚀 Started anonymized staging DB pull for %s (job %s)…\n", pname, job.ID)
		// Poll job until finished and print output.
		printed := 0
		ticker := time.NewTicker(1200 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-cmd.Context().Done():
				return cmd.Context().Err()
			case <-ticker.C:
			}
			var j struct {
				Status string `json:"status"`
				Output string `json:"output"`
				Error  string `json:"error"`
			}
			if err := client.do(http.MethodGet, "/api/v2/jobs/"+url.PathEscape(job.ID), nil, &j); err != nil {
				return err
			}
			if len(j.Output) > printed {
				fmt.Print(j.Output[printed:])
				printed = len(j.Output)
			}
			switch j.Status {
			case "running", "pending", "":
				continue
			case "succeeded":
				return nil
			case "failed":
				return fmt.Errorf("db-pull job failed: %s", j.Error)
			default:
				return fmt.Errorf("db-pull job ended with unexpected status %q: %s", j.Status, j.Error)
			}
		}
	},
}

func init() {
	vaultSealCmd.Flags().StringVarP(&vaultKeyFlag, "key", "k", "", "Vault passphrase/key (or set SLD_VAULT_KEY)")
	vaultSealCmd.Flags().BoolVar(&vaultIncludeAll, "all", false, "Seal all non-empty .env keys instead of secrets only")
	vaultUnsealCmd.Flags().StringVarP(&vaultKeyFlag, "key", "k", "", "Vault passphrase/key (or set SLD_VAULT_KEY)")
	vaultUnsealCmd.Flags().BoolVar(&vaultPreviewFlag, "preview", false, "Preview decrypted keys without modifying .env")
	vaultUnsealCmd.Flags().BoolVar(&vaultOverwriteFlag, "overwrite", false, "Overwrite existing non-empty keys in .env")
	vaultCmd.AddCommand(vaultKeygenCmd, vaultStatusCmd, vaultSealCmd, vaultUnsealCmd)

	dbPullCmd.PersistentFlags().StringVar(&dbPullDSN, "dsn", "", "Read-only staging DSN (mysql://... or postgres://..., or set SLD_STAGING_DSN)")
	dbPullRunCmd.Flags().IntVar(&dbPullMaxRows, "max-rows", 5000, "Max rows to pull per table (up to 100000)")
	dbPullRunCmd.Flags().BoolVar(&dbPullNoCheckpoint, "no-checkpoint", false, "Skip automatic local safety checkpoint")
	dbPullRunCmd.Flags().BoolVar(&dbPullNoTruncate, "no-truncate", false, "Do not replace/truncate existing local tables")
	dbPullRunCmd.Flags().StringSliceVar(&dbPullExclude, "exclude", nil, "Table names to exclude from pull")
	dbPullCmd.AddCommand(dbPullPreviewCmd, dbPullRunCmd)

	rootCmd.AddCommand(vaultCmd, dbPullCmd)
}

