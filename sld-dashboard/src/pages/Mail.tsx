import { useEffect, useMemo, useRef, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  CheckCheck,
  Code2,
  Download,
  ExternalLink,
  FileText,
  Inbox,
  ListTree,
  Loader2,
  Mail as MailIcon,
  MailOpen,
  Paperclip,
  RefreshCw,
  Search,
  Trash2,
  X,
} from "lucide-react";
import { v2, type MailAddress, type MailMessageSummary } from "@/api/v2";
import { Button } from "@/components/ui/Button";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

type BodyTab = "html" | "text" | "headers" | "raw";

function formatAddr(a?: MailAddress): string {
  if (!a) return "—";
  return a.Name ? `${a.Name} <${a.Address}>` : a.Address || "—";
}

function formatAddrList(list?: MailAddress[]): string {
  if (!list || list.length === 0) return "—";
  return list.map(formatAddr).join(", ");
}

function formatBytes(bytes: number): string {
  if (!bytes) return "0 B";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

function formatTime(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  const now = new Date();
  if (d.toDateString() === now.toDateString()) {
    return d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
  }
  return d.toLocaleDateString([], { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
}

export default function Mail() {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();
  const [searchParams, setSearchParams] = useSearchParams();
  const initialQuery = searchParams.get("q") || "";

  const [search, setSearch] = useState(initialQuery);
  const [debouncedQuery, setDebouncedQuery] = useState(initialQuery);
  const [onlyUnread, setOnlyUnread] = useState(false);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [bodyTab, setBodyTab] = useState<BodyTab>("html");
  const [busyAction, setBusyAction] = useState(false);
  const lastUrlQueryRef = useRef(initialQuery);

  // Sync search input only when the URL ?q= parameter changes externally
  // (e.g. clicking a project's Mail link), never clobbering active typing.
  useEffect(() => {
    const urlQ = searchParams.get("q") || "";
    if (urlQ !== lastUrlQueryRef.current) {
      lastUrlQueryRef.current = urlQ;
      setSearch(urlQ);
      setDebouncedQuery(urlQ);
    }
  }, [searchParams]);

  useEffect(() => {
    const t = setTimeout(() => {
      const trimmed = search.trim();
      setDebouncedQuery(trimmed);
      if (trimmed !== lastUrlQueryRef.current) {
        lastUrlQueryRef.current = trimmed;
        if (trimmed) {
          setSearchParams({ q: trimmed }, { replace: true });
        } else {
          setSearchParams({}, { replace: true });
        }
      }
    }, 250);
    return () => clearTimeout(t);
  }, [search, setSearchParams]);

  const listQuery = useQuery({
    queryKey: ["v2", "mail", "messages", debouncedQuery],
    queryFn: () => v2.mailMessages({ limit: 100, query: debouncedQuery || undefined }),
    refetchInterval: 8000,
  });

  const messages = useMemo(() => {
    const all = listQuery.data?.messages ?? [];
    return onlyUnread ? all.filter((m) => !m.Read) : all;
  }, [listQuery.data?.messages, onlyUnread]);

  const detailQuery = useQuery({
    queryKey: ["v2", "mail", "message", selectedId],
    queryFn: () => v2.mailMessage(selectedId!),
    enabled: Boolean(selectedId),
  });

  const rawQuery = useQuery({
    queryKey: ["v2", "mail", "raw", selectedId],
    queryFn: () => v2.mailRaw(selectedId!),
    enabled: Boolean(selectedId) && bodyTab === "raw",
  });

  // When a message is opened, mark it read and refresh the unread badge.
  const openMessage = (m: MailMessageSummary) => {
    setSelectedId(m.ID);
    setBodyTab("html");
    if (!m.Read) {
      v2.mailSetRead(true, [m.ID])
        .then(() => {
          queryClient.invalidateQueries({ queryKey: ["v2", "mail"] });
        })
        .catch(() => undefined);
    }
  };

  // Fall back to text tab automatically if selected message has no HTML body.
  useEffect(() => {
    if (detailQuery.data && !detailQuery.data.HTML && bodyTab === "html") {
      setBodyTab("text");
    }
  }, [detailQuery.data, bodyTab]);

  const invalidateMail = () => queryClient.invalidateQueries({ queryKey: ["v2", "mail"] });

  const markAllRead = async () => {
    setBusyAction(true);
    try {
      await v2.mailSetRead(true);
      invalidateMail();
      success("All messages marked as read");
    } catch (e) {
      toastError("Failed to update messages", (e as Error).message);
    } finally {
      setBusyAction(false);
    }
  };

  const toggleRead = async (id: string, read: boolean) => {
    try {
      await v2.mailSetRead(read, [id]);
      invalidateMail();
    } catch (e) {
      toastError("Failed to update message", (e as Error).message);
    }
  };

  const deleteMessages = async (ids?: string[]) => {
    setBusyAction(true);
    try {
      await v2.mailDelete(ids);
      if (!ids || (selectedId && ids.includes(selectedId))) {
        setSelectedId(null);
      }
      invalidateMail();
      success(ids && ids.length === 1 ? "Message deleted" : "Inbox cleared");
    } catch (e) {
      toastError("Failed to delete", (e as Error).message);
    } finally {
      setBusyAction(false);
    }
  };

  const available = listQuery.data?.available ?? true;
  const total = listQuery.data?.total ?? 0;
  const unread = listQuery.data?.unread ?? 0;
  const webUrl = listQuery.data?.web_url || "http://localhost:8025";
  const selectedSummary = messages.find((m) => m.ID === selectedId);
  const detail = detailQuery.data;

  return (
    <div className="flex flex-col h-[calc(100vh-var(--topbar-height)-2rem)] space-y-4">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3 bg-[var(--card)] p-4 rounded-xl border border-[var(--border)] shadow-sm">
        <div className="flex items-center gap-3">
          <div className="w-10 h-10 rounded-lg bg-indigo-500/15 flex items-center justify-center text-indigo-400">
            <MailIcon size={22} />
          </div>
          <div>
            <div className="flex items-center gap-2">
              <h1 className="text-xl font-bold text-[var(--foreground)]">Mail Inbox</h1>
              {unread > 0 && (
                <span className="px-2 py-0.5 rounded-full text-xs font-semibold bg-blue-500/15 text-blue-400">
                  {unread} unread
                </span>
              )}
            </div>
            <p className="text-xs text-[var(--muted-foreground)]">
              Local emails captured by Mailpit · SMTP{" "}
              <code className="px-1 py-0.5 rounded bg-[var(--secondary)] text-[var(--foreground)]">mailpit:1025</code>{" "}
              (or <code className="px-1 py-0.5 rounded bg-[var(--secondary)] text-[var(--foreground)]">127.0.0.1:1025</code>)
            </p>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <div className="relative">
            <Search size={14} className="absolute left-3 top-1/2 -translate-y-1/2 text-[var(--muted-foreground)]" />
            <input
              type="text"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="Search subject, recipient, body…"
              className="pl-8 pr-7 py-1.5 w-60 rounded-lg border border-[var(--border)] bg-[var(--background)] text-sm text-[var(--foreground)] focus:outline-none focus:ring-2 focus:ring-blue-500/20"
            />
            {search && (
              <button
                type="button"
                onClick={() => setSearch("")}
                className="absolute right-2 top-1/2 -translate-y-1/2 text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
              >
                <X size={13} />
              </button>
            )}
          </div>

          <button
            type="button"
            onClick={() => setOnlyUnread((v) => !v)}
            className={cn(
              "px-3 py-1.5 rounded-lg text-xs font-medium border transition-colors",
              onlyUnread
                ? "bg-blue-500/15 text-blue-400 border-blue-500/40"
                : "border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
            )}
          >
            Unread only
          </button>

          <Button size="sm" variant="secondary" disabled={busyAction || unread === 0} onClick={markAllRead}>
            <CheckCheck size={14} /> Mark all read
          </Button>
          <Button
            size="sm"
            variant="ghost"
            disabled={busyAction || total === 0}
            onClick={() => deleteMessages()}
            title="Delete all captured emails"
            className="text-red-400 hover:bg-red-500/10"
          >
            <Trash2 size={14} /> Clear
          </Button>
          <Button size="sm" variant="ghost" onClick={() => listQuery.refetch()} loading={listQuery.isFetching}>
            <RefreshCw size={14} />
          </Button>
          <a
            href={webUrl}
            target="_blank"
            rel="noopener noreferrer"
            className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border border-[var(--border)] text-xs text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
            title="Open full Mailpit UI"
          >
            Mailpit <ExternalLink size={12} />
          </a>
        </div>
      </div>

      {!available ? (
        <div className="flex-1 flex flex-col items-center justify-center rounded-xl border border-dashed border-[var(--border)] bg-[var(--card)] p-10 text-center space-y-3">
          <Inbox size={44} className="text-[var(--muted-foreground)] opacity-50" />
          <h2 className="text-lg font-semibold text-[var(--foreground)]">Mailpit is not running</h2>
          <p className="text-sm text-[var(--muted-foreground)] max-w-md">
            Start the Mailpit service on the{" "}
            <Link to="/plugins" className="text-blue-400 hover:underline">
              Plugins
            </Link>{" "}
            page (or via <code className="font-mono text-xs">docker compose up -d mailpit</code>) to capture outgoing
            emails from your local projects.
          </p>
        </div>
      ) : (
        <div className="flex-1 flex gap-4 overflow-hidden">
          {/* Message List */}
          <div className="w-[380px] flex-shrink-0 bg-[var(--card)] rounded-xl border border-[var(--border)] flex flex-col overflow-hidden">
            <div className="px-4 py-2.5 border-b border-[var(--border)] bg-[var(--background)]/60 flex items-center justify-between text-xs text-[var(--muted-foreground)]">
              <span>
                {messages.length} message{messages.length === 1 ? "" : "s"}
                {debouncedQuery ? ` matching "${debouncedQuery}"` : ""}
              </span>
              <span>{total} total</span>
            </div>

            <div className="flex-1 overflow-y-auto divide-y divide-[var(--border)]">
              {listQuery.isLoading ? (
                <div className="h-full flex items-center justify-center">
                  <Loader2 className="w-6 h-6 animate-spin text-blue-500" />
                </div>
              ) : messages.length === 0 ? (
                <div className="h-full flex flex-col items-center justify-center p-6 text-center text-[var(--muted-foreground)] space-y-2">
                  <Inbox size={36} strokeWidth={1.2} className="opacity-50" />
                  <p className="text-sm font-medium">No emails yet</p>
                  <p className="text-xs opacity-80">
                    Emails sent by Laravel, WordPress, Node, or any SLD project to Mailpit appear here automatically.
                  </p>
                </div>
              ) : (
                messages.map((m) => (
                  <button
                    key={m.ID}
                    type="button"
                    onClick={() => openMessage(m)}
                    className={cn(
                      "w-full text-left px-4 py-3 transition-colors hover:bg-[var(--card-hover)] flex flex-col gap-1",
                      selectedId === m.ID && "bg-[var(--card-hover)] border-l-2 border-l-blue-500",
                    )}
                  >
                    <div className="flex items-center justify-between gap-2">
                      <div className="flex items-center gap-2 min-w-0">
                        {!m.Read && <span className="w-2 h-2 rounded-full bg-blue-500 flex-shrink-0" />}
                        <span
                          className={cn(
                            "text-sm truncate",
                            !m.Read ? "font-semibold text-[var(--foreground)]" : "text-[var(--foreground)]/85",
                          )}
                        >
                          {m.Subject || "(no subject)"}
                        </span>
                      </div>
                      <span className="text-[11px] text-[var(--muted-foreground)] flex-shrink-0 font-mono">
                        {formatTime(m.Created)}
                      </span>
                    </div>
                    <div className="flex items-center justify-between gap-2 text-xs text-[var(--muted-foreground)]">
                      <span className="truncate">{formatAddr(m.From)}</span>
                      {Boolean(m.Attachments && m.Attachments > 0) && (
                        <span className="inline-flex items-center gap-0.5 text-[11px] flex-shrink-0">
                          <Paperclip size={11} /> {m.Attachments}
                        </span>
                      )}
                    </div>
                    {m.Snippet && (
                      <p className="text-xs text-[var(--muted-foreground)]/80 line-clamp-1">{m.Snippet}</p>
                    )}
                  </button>
                ))
              )}
            </div>
          </div>

          {/* Message Preview */}
          <div className="flex-1 bg-[var(--card)] rounded-xl border border-[var(--border)] flex flex-col overflow-hidden">
            {!selectedId ? (
              <div className="h-full flex flex-col items-center justify-center text-[var(--muted-foreground)] opacity-60 space-y-2">
                <MailOpen size={44} strokeWidth={1.2} />
                <p className="text-sm">Select a message to inspect</p>
              </div>
            ) : detailQuery.isLoading ? (
              <div className="h-full flex items-center justify-center">
                <Loader2 className="w-6 h-6 animate-spin text-blue-500" />
              </div>
            ) : !detail ? (
              <div className="h-full flex items-center justify-center text-sm text-red-400">
                Could not load message details.
              </div>
            ) : (
              <>
                <div className="p-4 border-b border-[var(--border)] space-y-2.5">
                  <div className="flex items-start justify-between gap-3">
                    <h2 className="text-lg font-semibold text-[var(--foreground)] break-words">
                      {detail.Subject || "(no subject)"}
                    </h2>
                    <div className="flex items-center gap-1.5 flex-shrink-0">
                      <Button
                        size="sm"
                        variant="ghost"
                        onClick={() => toggleRead(detail.ID, !(selectedSummary?.Read ?? true))}
                        title={selectedSummary?.Read === false ? "Mark read" : "Mark unread"}
                      >
                        <MailOpen size={14} /> {selectedSummary?.Read === false ? "Mark read" : "Mark unread"}
                      </Button>
                      <Button
                        size="sm"
                        variant="ghost"
                        onClick={() => deleteMessages([detail.ID])}
                        className="text-red-400 hover:bg-red-500/10"
                        title="Delete message"
                      >
                        <Trash2 size={14} />
                      </Button>
                    </div>
                  </div>

                  <div className="grid grid-cols-[64px_1fr] gap-y-1 text-xs">
                    <span className="text-[var(--muted-foreground)]">From</span>
                    <span className="font-mono text-[var(--foreground)] break-all">{formatAddr(detail.From)}</span>
                    <span className="text-[var(--muted-foreground)]">To</span>
                    <span className="font-mono text-[var(--foreground)] break-all">{formatAddrList(detail.To)}</span>
                    {detail.Cc && detail.Cc.length > 0 && (
                      <>
                        <span className="text-[var(--muted-foreground)]">Cc</span>
                        <span className="font-mono text-[var(--foreground)] break-all">{formatAddrList(detail.Cc)}</span>
                      </>
                    )}
                    <span className="text-[var(--muted-foreground)]">Date</span>
                    <span className="text-[var(--muted-foreground)]">
                      {new Date(detail.Date).toLocaleString()} · {formatBytes(detail.Size)}
                    </span>
                  </div>

                  {detail.Attachments && detail.Attachments.length > 0 && (
                    <div className="flex flex-wrap items-center gap-2 pt-1">
                      {detail.Attachments.map((att) => (
                        <a
                          key={att.PartID}
                          href={v2.mailAttachmentUrl(detail.ID, att.PartID)}
                          download={att.FileName}
                          className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-md border border-[var(--border)] bg-[var(--background)] text-xs text-[var(--foreground)] hover:border-blue-500/40"
                        >
                          <Paperclip size={12} className="text-blue-400" />
                          <span className="max-w-[200px] truncate">{att.FileName || `part-${att.PartID}`}</span>
                          <span className="text-[var(--muted-foreground)]">({formatBytes(att.Size)})</span>
                          <Download size={12} className="text-[var(--muted-foreground)]" />
                        </a>
                      ))}
                    </div>
                  )}

                  <div className="flex items-center gap-1 pt-1">
                    {(
                      [
                        { id: "html", label: "HTML", icon: MailIcon, disabled: !detail.HTML },
                        { id: "text", label: "Plain Text", icon: FileText, disabled: !detail.Text },
                        { id: "headers", label: "Headers", icon: ListTree, disabled: false },
                        { id: "raw", label: "Raw EML", icon: Code2, disabled: false },
                      ] as const
                    ).map((t) => {
                      const Icon = t.icon;
                      return (
                        <button
                          key={t.id}
                          type="button"
                          disabled={t.disabled}
                          onClick={() => setBodyTab(t.id)}
                          className={cn(
                            "inline-flex items-center gap-1.5 px-3 py-1 rounded-md text-xs font-medium transition-colors disabled:opacity-35",
                            bodyTab === t.id
                              ? "bg-[var(--primary)] text-[var(--primary-foreground)]"
                              : "text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)]",
                          )}
                        >
                          <Icon size={12} /> {t.label}
                        </button>
                      );
                    })}
                  </div>
                </div>

                <div className="flex-1 overflow-auto bg-[var(--background)]">
                  {bodyTab === "html" && detail.HTML ? (
                    <iframe
                      title={detail.Subject || "Email preview"}
                      sandbox="allow-popups allow-popups-to-escape-sandbox"
                      srcDoc={detail.HTML}
                      className="w-full h-full bg-white border-0"
                    />
                  ) : bodyTab === "text" ? (
                    <pre className="p-4 text-sm font-mono whitespace-pre-wrap break-words text-[var(--foreground)]">
                      {detail.Text || "(no plain-text body)"}
                    </pre>
                  ) : bodyTab === "headers" ? (
                    <div className="p-4 space-y-1.5 text-xs font-mono">
                      {Object.entries(detail.Headers ?? {}).length === 0 ? (
                        <p className="text-[var(--muted-foreground)]">No headers available.</p>
                      ) : (
                        Object.entries(detail.Headers ?? {})
                          .sort(([a], [b]) => a.localeCompare(b))
                          .map(([k, vals]) => (
                            <div
                              key={k}
                              className="grid grid-cols-[180px_1fr] gap-2 py-1 border-b border-[var(--border)]/50"
                            >
                              <span className="text-blue-400 font-semibold break-all">{k}</span>
                              <span className="text-[var(--foreground)] break-all">{vals.join(", ")}</span>
                            </div>
                          ))
                      )}
                    </div>
                  ) : rawQuery.isLoading ? (
                    <div className="p-6 flex items-center gap-2 text-xs text-[var(--muted-foreground)]">
                      <Loader2 size={14} className="animate-spin" /> Loading raw message…
                    </div>
                  ) : (
                    <pre className="p-4 text-xs font-mono whitespace-pre-wrap break-all text-[var(--muted-foreground)]">
                      {rawQuery.data || ""}
                    </pre>
                  )}
                </div>
              </>
            )}
          </div>
        </div>
      )}
    </div>
  );
}

