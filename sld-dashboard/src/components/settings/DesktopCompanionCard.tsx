import { useState } from "react";
import { Check, Copy, Command, Monitor } from "lucide-react";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/Card";

export function DesktopCompanionCard() {
  const [copied, setCopied] = useState(false);
  const cmd = "cd sld-desktop && npm install && npm run dev";

  const copy = () => {
    navigator.clipboard?.writeText(cmd).then(() => {
      setCopied(true);
      setTimeout(() => setCopied(false), 1800);
    }).catch(() => undefined);
  };

  return (
    <Card>
      <CardHeader>
        <div className="flex items-center gap-3">
          <div className="p-2 rounded-lg bg-cyan-500/10 text-cyan-400">
            <Monitor size={20} />
          </div>
          <div>
            <CardTitle className="text-lg">Desktop System Tray &amp; Global Quick Launcher</CardTitle>
            <CardDescription>
              Native Tauri v2 companion (<code className="font-mono text-xs">sld-desktop/</code>) with system tray status and{" "}
              <kbd className="rounded border border-[var(--border)] bg-[var(--background)] px-1.5 py-0.5 font-mono text-[10px]">
                Ctrl+Shift+Space
              </kbd>{" "}
              Spotlight launcher powered by <code className="font-mono text-xs">/api/v2/launcher</code>.
            </CardDescription>
          </div>
        </div>
      </CardHeader>
      <CardContent className="pt-0 space-y-2.5 text-xs text-[var(--muted-foreground)]">
        <div className="flex items-center justify-between gap-2 rounded-lg border border-[var(--border)] bg-[var(--background)] px-3 py-2 font-mono text-[11px] text-[var(--foreground)]">
          <span className="inline-flex items-center gap-2 truncate">
            <Command size={13} className="text-cyan-400 shrink-0" />
            <span className="truncate">{cmd}</span>
          </span>
          <button
            type="button"
            onClick={copy}
            className="inline-flex items-center gap-1 shrink-0 text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
          >
            {copied ? <Check size={12} className="text-emerald-400" /> : <Copy size={12} />}
            {copied ? "Copied" : "Copy"}
          </button>
        </div>
        <p>
          Build native Windows (<code className="font-mono">.msi</code>), macOS (<code className="font-mono">.dmg</code>), or Linux (
          <code className="font-mono">.AppImage</code>) installers with <code className="font-mono">npm run build</code> inside{" "}
          <code className="font-mono">sld-desktop/</code>.
        </p>
      </CardContent>
    </Card>
  );
}

