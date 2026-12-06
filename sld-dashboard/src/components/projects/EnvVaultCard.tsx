import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, Copy, Eye, EyeOff, KeyRound, Lock, ShieldCheck, Trash2, Unlock } from "lucide-react";
import { v2, type EnvVaultUnsealResponse } from "@/api/v2";
import { Button } from "@/components/ui/Button";
import { useToast } from "@/hooks/useToast";

export function EnvVaultCard({
  projectId,
  onApplied,
}: {
  projectId: string;
  onApplied?: () => void;
}) {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();

  const [passphrase, setPassphrase] = useState("");
  const [showPassphrase, setShowPassphrase] = useState(false);
  const [includeAll, setIncludeAll] = useState(false);
  const [overwrite, setOverwrite] = useState(false);
  const [busy, setBusy] = useState<string | null>(null);
  const [copiedKey, setCopiedKey] = useState(false);
  const [preview, setPreview] = useState<EnvVaultUnsealResponse | null>(null);

  const { data: vault, isLoading } = useQuery({
    queryKey: ["v2", "vault", projectId],
    queryFn: () => v2.projectVault(projectId),
  });

  const handleKeygen = async () => {
    setBusy("keygen");
    try {
      const res = await v2.vaultKeygen();
      setPassphrase(res.key);
      try {
        await navigator.clipboard.writeText(res.key);
        setCopiedKey(true);
        setTimeout(() => setCopiedKey(false), 2000);
      } catch {
        /* clipboard optional */
      }
      success("Team Vault Key generated", "Share this key out-of-band (1Password/Bitwarden). SLD never stores it.");
    } catch (e) {
      toastError("Keygen failed", (e as Error).message);
    } finally {
      setBusy(null);
    }
  };

  const handleSeal = async () => {
    if (passphrase.trim().length < 8) {
      toastError("Passphrase too short", "Use at least 8 characters or click Generate Team Key.");
      return;
    }
    setBusy("seal");
    try {
      const res = await v2.sealProjectVault(projectId, {
        passphrase: passphrase.trim(),
        include_all: includeAll,
      });
      setPreview(null);
      queryClient.invalidateQueries({ queryKey: ["v2", "vault", projectId] });
      success("Vault sealed (.sld/vault.enc)", `Encrypted ${res.key_count} key(s) with AES-256-GCM.`);
    } catch (e) {
      toastError("Seal failed", (e as Error).message);
    } finally {
      setBusy(null);
    }
  };

  const handleUnseal = async (apply: boolean) => {
    if (!passphrase.trim()) {
      toastError("Passphrase required", "Enter your team vault key to decrypt .sld/vault.enc.");
      return;
    }
    setBusy(apply ? "apply" : "preview");
    try {
      const res = await v2.unsealProjectVault(projectId, {
        passphrase: passphrase.trim(),
        apply,
        overwrite,
      });
      if (apply) {
        setPreview(null);
        queryClient.invalidateQueries({ queryKey: ["v2", "env", projectId] });
        queryClient.invalidateQueries({ queryKey: ["v2", "env-diff", projectId] });
        onApplied?.();
        success(
          "Vault unsealed into .env",
          `Added ${res.added ?? 0}, updated ${res.updated ?? 0}, skipped ${res.skipped ?? 0} key(s).`,
        );
      } else {
        setPreview(res);
      }
    } catch (e) {
      toastError("Unseal failed", (e as Error).message);
    } finally {
      setBusy(null);
    }
  };

  const handleDelete = async () => {
    if (!window.confirm("Delete .sld/vault.enc from this project?")) return;
    setBusy("delete");
    try {
      await v2.deleteProjectVault(projectId);
      setPreview(null);
      queryClient.invalidateQueries({ queryKey: ["v2", "vault", projectId] });
      success("Vault deleted", ".sld/vault.enc removed.");
    } catch (e) {
      toastError("Delete failed", (e as Error).message);
    } finally {
      setBusy(null);
    }
  };

  return (
    <section className="rounded-lg border border-[var(--border)] bg-[var(--card)] p-4 space-y-3 mb-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <Lock size={15} className="text-emerald-400" />
          <h2 className="text-sm font-semibold text-[var(--foreground)]">Encrypted Team Env Vault</h2>
          <span className="inline-flex items-center gap-1 rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2 py-0.5 text-[10px] font-medium text-emerald-300">
            <ShieldCheck size={11} /> AES-256-GCM · Git-Safe
          </span>
        </div>

        {vault?.exists && (
          <div className="flex items-center gap-2 text-[11px] text-[var(--muted-foreground)] font-mono">
            <span>
              .sld/vault.enc · {vault.key_count} key(s)
              {vault.updated_at ? ` · ${new Date(vault.updated_at).toLocaleString()}` : ""}
            </span>
            <button
              type="button"
              disabled={busy !== null}
              onClick={handleDelete}
              title="Delete .sld/vault.enc"
              className="text-[var(--muted-foreground)] hover:text-red-400 transition-colors"
            >
              <Trash2 size={13} />
            </button>
          </div>
        )}
      </div>

      <p className="text-xs text-[var(--muted-foreground)]">
        Encrypt sensitive <code className="font-mono">.env</code> secrets into a committable{" "}
        <code className="font-mono">.sld/vault.enc</code> file so teammates can unseal them in one click or via{" "}
        <code className="font-mono">sld team apply --vault-key ...</code>. SLD never saves your vault passphrase on disk.
      </p>

      <div className="flex flex-wrap items-center gap-2">
        <div className="relative flex-1 min-w-[220px]">
          <input
            type={showPassphrase ? "text" : "password"}
            value={passphrase}
            onChange={(e) => setPassphrase(e.target.value)}
            placeholder="Team vault passphrase or sld_vault_… key (min 8 chars)"
            autoComplete="off"
            className="w-full h-8 rounded-lg border border-[var(--border)] bg-[var(--background)] pl-3 pr-8 text-xs font-mono text-[var(--foreground)] focus:outline-none focus:ring-2 focus:ring-[var(--ring)]"
          />
          <button
            type="button"
            onClick={() => setShowPassphrase((v) => !v)}
            className="absolute right-2 top-1/2 -translate-y-1/2 text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
            title={showPassphrase ? "Hide passphrase" : "Show passphrase"}
          >
            {showPassphrase ? <EyeOff size={13} /> : <Eye size={13} />}
          </button>
        </div>
        <Button size="sm" variant="outline" loading={busy === "keygen"} disabled={busy !== null} onClick={handleKeygen}>
          {copiedKey ? <Check size={13} className="text-emerald-400" /> : <KeyRound size={13} />}
          {copiedKey ? "Copied Key" : "Generate Key"}
        </Button>
        {passphrase && (
          <Button
            size="sm"
            variant="ghost"
            onClick={() => {
              navigator.clipboard?.writeText(passphrase).then(() => {
                setCopiedKey(true);
                setTimeout(() => setCopiedKey(false), 1800);
              }).catch(() => undefined);
            }}
            title="Copy current passphrase"
          >
            <Copy size={13} />
          </Button>
        )}
      </div>

      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-4 text-xs text-[var(--muted-foreground)]">
          <label className="inline-flex items-center gap-1.5 cursor-pointer select-none">
            <input
              type="checkbox"
              checked={includeAll}
              onChange={(e) => setIncludeAll(e.target.checked)}
              className="rounded border-[var(--border)]"
            />
            Seal all non-empty keys (default: secrets only)
          </label>
          {vault?.exists && (
            <label className="inline-flex items-center gap-1.5 cursor-pointer select-none">
              <input
                type="checkbox"
                checked={overwrite}
                onChange={(e) => setOverwrite(e.target.checked)}
                className="rounded border-[var(--border)]"
              />
              Overwrite existing .env values on unseal
            </label>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" loading={busy === "seal"} disabled={busy !== null} onClick={handleSeal}>
            <Lock size={13} /> {vault?.exists ? "Re-seal Vault" : "Seal .env into Vault"}
          </Button>
          {vault?.exists && (
            <>
              <Button size="sm" variant="outline" loading={busy === "preview"} disabled={busy !== null} onClick={() => handleUnseal(false)}>
                <Eye size={13} /> Preview Keys
              </Button>
              <Button size="sm" variant="secondary" loading={busy === "apply"} disabled={busy !== null} onClick={() => handleUnseal(true)}>
                <Unlock size={13} /> Unseal into .env
              </Button>
            </>
          )}
        </div>
      </div>

      {!isLoading && vault?.exists && vault.key_names.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5 pt-1">
          <span className="text-[11px] text-[var(--muted-foreground)]">Encrypted keys:</span>
          {vault.key_names.map((k) => (
            <span
              key={k}
              className="rounded border border-[var(--border)] bg-[var(--background)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--foreground)]"
            >
              {k}
            </span>
          ))}
        </div>
      )}

      {preview?.entries && preview.entries.length > 0 && (
        <div className="rounded-lg border border-emerald-500/30 bg-emerald-500/5 p-3 space-y-2 text-xs">
          <div className="flex items-center justify-between">
            <span className="font-semibold text-emerald-300">
              Decrypted Preview ({preview.key_count} keys — not yet written to .env)
            </span>
            <button
              type="button"
              onClick={() => setPreview(null)}
              className="text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
            >
              Dismiss
            </button>
          </div>
          <div className="divide-y divide-[var(--border)]">
            {preview.entries.map((e) => (
              <div key={e.key} className="py-1 flex flex-wrap items-center justify-between gap-2 font-mono text-[11px]">
                <span className="text-[var(--foreground)]">{e.key}</span>
                <div className="flex items-center gap-2">
                  <span className="text-[var(--muted-foreground)]">{e.masked_value}</span>
                  <span
                    className={
                      !e.present_in_env
                        ? "text-emerald-300"
                        : e.differs
                          ? "text-amber-300"
                          : "text-[var(--muted-foreground)]"
                    }
                  >
                    {!e.present_in_env ? "missing in .env" : e.differs ? "differs" : "matches"}
                  </span>
                </div>
              </div>
            ))}
          </div>
        </div>
      )}
    </section>
  );
}

