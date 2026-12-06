import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Bot, Check, Copy, Terminal, Wrench } from "lucide-react";
import { v2 } from "@/api/v2";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/Card";
import { Button } from "@/components/ui/Button";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

type SnippetKind = "stdio_docker" | "http" | "stdio_host";

export function McpSettingsCard() {
  const { success, error: toastError } = useToast();
  const [kind, setKind] = useState<SnippetKind>("stdio_docker");
  const [showTools, setShowTools] = useState(false);
  const [copied, setCopied] = useState(false);

  const { data, isLoading, isError, error } = useQuery({
    queryKey: ["v2", "mcp", "config"],
    queryFn: v2.mcpConfig,
  });

  const snippet = data?.configs[kind] ?? "";

  const copySnippet = async () => {
    if (!snippet) return;
    try {
      await navigator.clipboard.writeText(snippet);
      setCopied(true);
      success("MCP config copied", "Paste into Antigravity, Cursor, or Claude Code MCP settings.");
      setTimeout(() => setCopied(false), 1800);
    } catch {
      toastError("Copy failed", "Clipboard unavailable.");
    }
  };

  return (
    <Card>
      <CardHeader>
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-3">
            <div className="p-2 rounded-lg bg-[var(--primary)]/10 text-[var(--primary)]">
              <Bot size={20} />
            </div>
            <div>
              <CardTitle className="text-lg">Local MCP Server (AI Agent Bridge)</CardTitle>
              <CardDescription>
                Connect Antigravity, Cursor, or Claude Code to inspect logs, query read-only SQL, analyze N+1 digests, and control local projects.
              </CardDescription>
            </div>
          </div>
          {data && (
            <span className="px-2.5 py-1 rounded-full text-xs font-mono border border-emerald-500/30 bg-emerald-500/10 text-emerald-300">
              MCP {data.protocol_version} · {data.tools.length} tools
            </span>
          )}
        </div>
      </CardHeader>

      <CardContent className="space-y-4 pt-0">
        {isError ? (
          <div className="rounded-lg border border-red-500/30 bg-red-500/10 p-3 text-xs text-red-300">
            Could not load MCP server configuration: {(error as Error)?.message || "unknown error"}
          </div>
        ) : isLoading ? (
          <p className="text-xs text-[var(--muted-foreground)]">Loading MCP configuration…</p>
        ) : (
          <>
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="inline-flex rounded-lg border border-[var(--border)] bg-[var(--background)] p-0.5 text-xs">
                {(
                  [
                    { id: "stdio_docker", label: "Docker Stdio (Recommended)" },
                    { id: "http", label: "HTTP Endpoint" },
                    { id: "stdio_host", label: "Host CLI Stdio" },
                  ] as const
                ).map((tab) => (
                  <button
                    key={tab.id}
                    type="button"
                    onClick={() => setKind(tab.id)}
                    className={cn(
                      "px-2.5 py-1 rounded-md transition-colors",
                      kind === tab.id
                        ? "bg-[var(--primary)]/15 text-[var(--primary)] font-medium"
                        : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
                    )}
                  >
                    {tab.label}
                  </button>
                ))}
              </div>

              <div className="flex items-center gap-2">
                <Button size="sm" variant="outline" onClick={() => setShowTools((v) => !v)}>
                  <Wrench size={13} /> {showTools ? "Hide Tools" : `View ${data?.tools.length ?? 0} Tools`}
                </Button>
                <Button size="sm" onClick={copySnippet} disabled={!snippet}>
                  {copied ? <Check size={13} /> : <Copy size={13} />} {copied ? "Copied" : "Copy Config"}
                </Button>
              </div>
            </div>

            <pre className="rounded-lg border border-[var(--border)] bg-[var(--background)] p-3 text-xs font-mono text-[var(--foreground)] overflow-x-auto">
              {snippet}
            </pre>

            <p className="text-xs text-[var(--muted-foreground)] flex items-center gap-1.5">
              <Terminal size={13} />
              <span>
                Replace <code className="font-mono">&lt;YOUR_SLD_ADMIN_TOKEN&gt;</code> with a token from{" "}
                <code className="font-mono">docker exec {data?.container_name ?? "sld-app-1"} sld token</code>. Print anytime with{" "}
                <code className="font-mono">sld mcp config</code>.
              </span>
            </p>

            {showTools && data && (
              <div className="grid grid-cols-1 md:grid-cols-2 gap-2 pt-1">
                {data.tools.map((t) => (
                  <div
                    key={t.name}
                    className="rounded-lg border border-[var(--border)] bg-[var(--muted)]/20 p-2.5 space-y-1"
                  >
                    <p className="text-xs font-mono font-semibold text-[var(--foreground)]">{t.name}</p>
                    <p className="text-xs text-[var(--muted-foreground)]">{t.description}</p>
                  </div>
                ))}
              </div>
            )}
          </>
        )}
      </CardContent>
    </Card>
  );
}

