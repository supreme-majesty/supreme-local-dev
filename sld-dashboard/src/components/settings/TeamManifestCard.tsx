import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import {
  AlertTriangle,
  CheckCircle2,
  Copy,
  Download,
  FileCode2,
  Play,
  RefreshCw,
  Upload,
  Users,
  XCircle,
} from "lucide-react";
import { v2, type TeamApplyResponse, type TeamValidateResponse } from "@/api/v2";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/Card";
import { Button } from "@/components/ui/Button";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

export function TeamManifestCard() {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();

  const [yamlText, setYamlText] = useState("");
  const [loadingExport, setLoadingExport] = useState(false);
  const [validating, setValidating] = useState(false);
  const [applying, setApplying] = useState(false);

  const [plan, setPlan] = useState<TeamValidateResponse | null>(null);
  const [applyRes, setApplyRes] = useState<TeamApplyResponse | null>(null);

  const [installPlugins, setInstallPlugins] = useState(true);
  const [cloneMissing, setCloneMissing] = useState(true);
  const [applyEnv, setApplyEnv] = useState(true);
  const [applyAutostart, setApplyAutostart] = useState(true);
  const [vaultPassphrase, setVaultPassphrase] = useState("");

  const handleExport = async () => {
    setLoadingExport(true);
    setApplyRes(null);
    try {
      const res = await v2.teamManifest();
      setYamlText(res.yaml);
      const val = await v2.validateTeamManifest(res.yaml);
      setPlan(val);
      success("Manifest exported", "Sanitized sld.team.yaml generated (secrets stripped).");
    } catch (e) {
      toastError("Export failed", (e as Error).message);
    } finally {
      setLoadingExport(false);
    }
  };

  const handleValidate = async () => {
    if (!yamlText.trim()) return;
    setValidating(true);
    setApplyRes(null);
    try {
      const val = await v2.validateTeamManifest(yamlText);
      setPlan(val);
    } catch (e) {
      toastError("Validation failed", (e as Error).message);
    } finally {
      setValidating(false);
    }
  };

  const handleApply = async (dryRun: boolean) => {
    if (!yamlText.trim()) return;
    setApplying(true);
    try {
      const res = await v2.applyTeamManifest({
        yaml: yamlText,
        dry_run: dryRun,
        install_plugins: installPlugins,
        clone_missing: cloneMissing,
        apply_env_defaults: applyEnv,
        apply_autostart: applyAutostart,
        ...(vaultPassphrase.trim() ? { vault_passphrase: vaultPassphrase.trim(), unseal_vaults: true } : {}),
      });
      setApplyRes(res);
      if (!dryRun) {
        queryClient.invalidateQueries({ queryKey: ["v2", "projects"] });
        queryClient.invalidateQueries({ queryKey: ["plugins"] });
        const val = await v2.validateTeamManifest(yamlText);
        setPlan(val);
        if (res.failed === 0) {
          success("Team manifest applied", `${res.applied} applied, ${res.skipped} skipped.`);
        } else {
          toastError("Applied with errors", `${res.applied} applied, ${res.failed} failed.`);
        }
      }
    } catch (e) {
      toastError("Apply failed", (e as Error).message);
    } finally {
      setApplying(false);
    }
  };

  const handleFileUpload = (file: File | undefined) => {
    if (!file) return;
    const reader = new FileReader();
    reader.onload = async () => {
      const text = String(reader.result ?? "");
      setYamlText(text);
      setApplyRes(null);
      try {
        const val = await v2.validateTeamManifest(text);
        setPlan(val);
      } catch {
        // user can click Validate to inspect error
      }
    };
    reader.readAsText(file);
  };

  const handleCopy = async () => {
    if (!yamlText) return;
    try {
      await navigator.clipboard.writeText(yamlText);
      success("Copied", "sld.team.yaml copied to clipboard.");
    } catch {
      toastError("Copy failed", "Clipboard unavailable in this context.");
    }
  };

  return (
    <Card>
      <CardHeader>
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-3">
            <div className="p-2 rounded-lg bg-[var(--primary)]/10 text-[var(--primary)]">
              <Users size={20} />
            </div>
            <div>
              <CardTitle className="text-lg">Team Onboarding Manifest (sld.team.yaml)</CardTitle>
              <CardDescription>
                Export your workspace stack without secrets, or validate and apply a shared{" "}
                <code className="font-mono text-xs">sld.team.yaml</code> in one click.
              </CardDescription>
            </div>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Button size="sm" variant="outline" loading={loadingExport} onClick={handleExport}>
              <FileCode2 size={14} /> Generate from Workspace
            </Button>
            <a
              href={v2.teamManifestDownloadUrl()}
              download="sld.team.yaml"
              className="inline-flex items-center gap-1.5 h-8 px-2.5 rounded-lg text-xs font-medium border border-[var(--border)] text-[var(--foreground)] hover:bg-[var(--card-hover)] transition-colors"
            >
              <Download size={14} /> Download
            </a>
            <label className="inline-flex items-center gap-1.5 h-8 px-2.5 rounded-lg text-xs font-medium border border-[var(--border)] text-[var(--foreground)] hover:bg-[var(--card-hover)] cursor-pointer transition-colors">
              <Upload size={14} /> Load File
              <input
                type="file"
                accept=".yaml,.yml,text/yaml"
                className="hidden"
                onChange={(e) => handleFileUpload(e.target.files?.[0])}
              />
            </label>
          </div>
        </div>
      </CardHeader>

      <CardContent className="space-y-4 pt-0">
        <div className="space-y-2">
          <div className="flex items-center justify-between">
            <span className="text-xs font-medium text-[var(--muted-foreground)]">
              Manifest YAML (also works via <code className="font-mono">sld team apply sld.team.yaml</code>)
            </span>
            {yamlText && (
              <button
                type="button"
                onClick={handleCopy}
                className="inline-flex items-center gap-1 text-xs text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
              >
                <Copy size={12} /> Copy YAML
              </button>
            )}
          </div>
          <textarea
            value={yamlText}
            onChange={(e) => {
              setYamlText(e.target.value);
              setPlan(null);
            }}
            rows={11}
            spellCheck={false}
            placeholder={"version: 1\nname: Engineering Local Stack\nplugins:\n  - redis\n  - mailpit\nprojects:\n  - name: api\n    folder: api\n    repo: https://github.com/acme/api.git\n    branch: main\n    env_defaults:\n      APP_ENV: local"}
            className="w-full rounded-lg border border-[var(--border)] bg-[var(--background)] p-3 font-mono text-xs text-[var(--foreground)] focus:outline-none focus:ring-2 focus:ring-[var(--ring)]"
          />
        </div>

        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex flex-wrap items-center gap-4 text-xs text-[var(--muted-foreground)]">
            <label className="inline-flex items-center gap-1.5 cursor-pointer">
              <input
                type="checkbox"
                checked={installPlugins}
                onChange={(e) => setInstallPlugins(e.target.checked)}
                className="rounded border-[var(--border)]"
              />
              Install/start plugins
            </label>
            <label className="inline-flex items-center gap-1.5 cursor-pointer">
              <input
                type="checkbox"
                checked={cloneMissing}
                onChange={(e) => setCloneMissing(e.target.checked)}
                className="rounded border-[var(--border)]"
              />
              Clone missing repos
            </label>
            <label className="inline-flex items-center gap-1.5 cursor-pointer">
              <input
                type="checkbox"
                checked={applyEnv}
                onChange={(e) => setApplyEnv(e.target.checked)}
                className="rounded border-[var(--border)]"
              />
              Seed missing .env defaults
            </label>
            <label className="inline-flex items-center gap-1.5 cursor-pointer">
              <input
                type="checkbox"
                checked={applyAutostart}
                onChange={(e) => setApplyAutostart(e.target.checked)}
                className="rounded border-[var(--border)]"
              />
              Apply autostart
            </label>
            <input
              type="password"
              value={vaultPassphrase}
              onChange={(e) => setVaultPassphrase(e.target.value)}
              placeholder="Optional Team Vault Key (unseals .sld/vault.enc)"
              autoComplete="off"
              className="h-7 w-72 rounded-md border border-[var(--border)] bg-[var(--background)] px-2.5 text-xs font-mono text-[var(--foreground)] focus:outline-none focus:ring-2 focus:ring-[var(--ring)]"
            />
          </div>

          <div className="flex items-center gap-2">
            <Button
              size="sm"
              variant="outline"
              disabled={!yamlText.trim() || applying}
              loading={validating}
              onClick={handleValidate}
            >
              <RefreshCw size={14} /> Validate &amp; Plan
            </Button>
            <Button
              size="sm"
              variant="outline"
              disabled={!yamlText.trim() || validating}
              loading={applying}
              onClick={() => handleApply(true)}
            >
              Dry Run
            </Button>
            <Button
              size="sm"
              disabled={!yamlText.trim() || validating || (plan !== null && !plan.valid)}
              loading={applying}
              onClick={() => handleApply(false)}
            >
              <Play size={14} /> Apply Manifest
            </Button>
          </div>
        </div>

        {plan && (
          <div className="rounded-lg border border-[var(--border)] bg-[var(--muted)]/20 p-3 space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
              <div className="flex items-center gap-2 font-medium">
                {plan.valid ? (
                  <span className="inline-flex items-center gap-1 text-emerald-400">
                    <CheckCircle2 size={14} /> Manifest valid
                  </span>
                ) : (
                  <span className="inline-flex items-center gap-1 text-red-400">
                    <XCircle size={14} /> Manifest has errors
                  </span>
                )}
              </div>
              {plan.valid && (
                <div className="flex items-center gap-3 text-[var(--muted-foreground)]">
                  <span>Ready: {plan.summary.ready}</span>
                  <span>Actions needed: {plan.summary.actions_needed}</span>
                  {plan.summary.warnings > 0 && (
                    <span className="text-amber-400">Warnings: {plan.summary.warnings}</span>
                  )}
                </div>
              )}
            </div>

            {plan.errors && plan.errors.length > 0 && (
              <ul className="space-y-1 text-xs text-red-400 list-disc pl-4">
                {plan.errors.map((err, i) => (
                  <li key={i}>{err}</li>
                ))}
              </ul>
            )}

            {plan.warnings && plan.warnings.length > 0 && (
              <div className="rounded-md border border-amber-500/30 bg-amber-500/10 p-2 text-xs text-amber-300 space-y-1">
                {plan.warnings.map((w, i) => (
                  <div key={i} className="flex items-start gap-1.5">
                    <AlertTriangle size={13} className="mt-0.5 shrink-0" />
                    <span>{w}</span>
                  </div>
                ))}
              </div>
            )}

            {plan.plugins.length > 0 && (
              <div className="space-y-1">
                <p className="text-[11px] font-semibold uppercase tracking-wide text-[var(--muted-foreground)]">
                  Plugins ({plan.plugins.length})
                </p>
                <div className="flex flex-wrap gap-1.5">
                  {plan.plugins.map((pl) => (
                    <span
                      key={pl.id}
                      title={pl.detail}
                      className={cn(
                        "inline-flex items-center gap-1.5 px-2 py-0.5 rounded-full text-xs border font-mono",
                        pl.status === "running"
                          ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-300"
                          : pl.status === "unknown"
                            ? "border-amber-500/30 bg-amber-500/10 text-amber-300"
                            : "border-cyan-500/30 bg-cyan-500/10 text-cyan-300",
                      )}
                    >
                      {pl.id}
                      <span className="opacity-75 text-[10px]">({pl.status})</span>
                    </span>
                  ))}
                </div>
              </div>
            )}

            {plan.projects.length > 0 && (
              <div className="space-y-1.5">
                <p className="text-[11px] font-semibold uppercase tracking-wide text-[var(--muted-foreground)]">
                  Projects ({plan.projects.length})
                </p>
                <div className="divide-y divide-[var(--border)] rounded-md border border-[var(--border)] bg-[var(--background)]/60">
                  {plan.projects.map((pr) => (
                    <div key={pr.folder} className="flex flex-wrap items-center justify-between gap-2 px-3 py-2 text-xs">
                      <div className="min-w-0">
                        <span className="font-medium text-[var(--foreground)]">{pr.name}</span>{" "}
                        <span className="font-mono text-[var(--muted-foreground)]">({pr.folder})</span>
                        {pr.branch && (
                          <span className="ml-2 text-[10px] font-mono text-cyan-300">@{pr.branch}</span>
                        )}
                      </div>
                      <span
                        className={cn(
                          "px-2 py-0.5 rounded-full text-[11px] border",
                          pr.status === "ready"
                            ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-300"
                            : pr.status === "missing_no_repo"
                              ? "border-amber-500/30 bg-amber-500/10 text-amber-300"
                              : "border-cyan-500/30 bg-cyan-500/10 text-cyan-300",
                        )}
                      >
                        {pr.detail}
                      </span>
                    </div>
                  ))}
                </div>
              </div>
            )}
          </div>
        )}

        {applyRes && (
          <div className="rounded-lg border border-[var(--border)] bg-[var(--background)] p-3 space-y-2">
            <div className="flex items-center justify-between text-xs font-medium">
              <span>{applyRes.dry_run ? "Dry-Run Preview" : "Apply Results"}</span>
              <span className="text-[var(--muted-foreground)]">
                {applyRes.applied} applied · {applyRes.skipped} skipped · {applyRes.failed} failed
              </span>
            </div>
            <div className="space-y-1 max-h-56 overflow-y-auto font-mono text-xs">
              {applyRes.steps.map((s, i) => (
                <div key={i} className="flex items-center justify-between gap-2 py-1 border-b border-[var(--border)]/50 last:border-0">
                  <span className="truncate">
                    <span className="uppercase text-[10px] text-[var(--muted-foreground)] mr-2">{s.kind}</span>
                    <span className="text-[var(--foreground)]">{s.target}</span>
                    <span className="text-[var(--muted-foreground)] ml-2">— {s.detail}</span>
                  </span>
                  <span
                    className={cn(
                      "shrink-0 px-1.5 py-0.5 rounded text-[10px]",
                      s.status === "applied"
                        ? "bg-emerald-500/15 text-emerald-300"
                        : s.status === "failed"
                          ? "bg-red-500/15 text-red-300"
                          : "bg-[var(--muted)] text-[var(--muted-foreground)]",
                    )}
                  >
                    {s.status}
                  </span>
                </div>
              ))}
            </div>
          </div>
        )}
      </CardContent>
    </Card>
  );
}

