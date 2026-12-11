"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { formatDistanceToNow, isThisMonth } from "date-fns";
import { useQueryState } from "nuqs";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent } from "@/components/ui/card";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter,
  DialogHeader, DialogTitle, DialogTrigger,
} from "@/components/ui/dialog";
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem,
  DropdownMenuSeparator, DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  Select, SelectContent, SelectItem, SelectTrigger, SelectValue,
} from "@/components/ui/select";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { EmptyState } from "@/components/shared/empty-state";
import { ConfirmationDialog } from "@/components/shared/confirmation-dialog";
import { cn } from "@/lib/utils";
import { backendUrl } from "@/lib/backend";
import { useAuth } from "@/lib/auth-context";
import { useWorkspaceStore } from "@/lib/store/workspace-store";
import { useFeature } from "@/lib/hooks/use-plan-features";
import { ProBadge, useUpgrade } from "@/components/billing/premium-lock";
import { triggerUpgrade } from "@/lib/store/upgrade-store";
import {
  IconAlertTriangle, IconCalendarTime, IconChecks, IconClock, IconDots, IconDownload,
  IconExternalLink, IconEye, IconFileTypeCsv, IconFileTypePdf, IconLink, IconListSearch,
  IconLoader2, IconMail, IconPlus, IconRefresh, IconReportAnalytics, IconSearch,
  IconTrash, IconX,
} from "@tabler/icons-react";

interface ReportParams {
  date_range?: string;
  schedule?: string;
  email?: string;
  metrics?: string[];
}

interface Report {
  id: string;
  name: string;
  report_type: string;
  format: string;
  status: string;
  file_url?: string;
  file_size?: number;
  parameters?: ReportParams;
  created_at: string;
  generated_at?: string | null;
}

interface ReportViewRow {
  id: string;
  viewerName: string;
  viewerEmail: string;
  format: string;
  ipAddress: string;
  userAgent: string;
  viewedAt: string;
}

interface ReportViewsResponse {
  views: ReportViewRow[];
  total: number;
  uniqueViewers: number;
  lastViewedAt: string | null;
}

// Static config

const SCHEDULE_OPTIONS = [
  { value: "one-time", label: "One-time (Now)" },
  { value: "daily", label: "Daily" },
  { value: "weekly", label: "Weekly" },
  { value: "monthly", label: "Monthly" },
];

const FORMAT_OPTIONS = [
  { value: "pdf", label: "PDF Report", hint: "Formatted, print-ready summary" },
  { value: "zip", label: "Data ZIP", hint: "BI-ready CSV files" },
];

const DATE_RANGES = [
  { value: "7d", label: "Last 7 days" },
  { value: "30d", label: "Last 30 days" },
  { value: "90d", label: "Last 90 days" },
  { value: "ytd", label: "Year to date" },
  { value: "all", label: "All time" },
];

const ALL_METRICS = [
  { id: "clicks", label: "Clicks" },
  { id: "unique_visitors", label: "Unique Visitors" },
  { id: "geography", label: "Geography" },
  { id: "devices", label: "Devices" },
  { id: "referrers", label: "Referrers" },
  { id: "utm", label: "UTM Parameters" },
];

const RANGE_LABELS: Record<string, string> = {
  "7d": "Last 7 days", "30d": "Last 30 days", "90d": "Last 90 days",
  ytd: "Year to date", all: "All time",
};

// For the summary sentence under the form ("covers the last 30 days").
const RANGE_PHRASES: Record<string, string> = {
  "7d": "the last 7 days", "30d": "the last 30 days", "90d": "the last 90 days",
  ytd: "the year to date", all: "all time",
};

// Same cap as the server (maxReportRecipients in report_fixes.go).
const MAX_RECIPIENTS = 10;

// Splits the recipient field the way the server does (commas or semicolons) so
// a bad address is named next to the field instead of in a toast after the
// request. Only a shape check: the server's net/mail parse has the final say.
function parseRecipients(raw: string): { list: string[]; invalid?: string } {
  const seen = new Set<string>();
  const list: string[] = [];
  for (const part of raw.split(/[,;]/)) {
    const addr = part.trim();
    if (!addr) continue;
    if (!/^[^\s@<>()",;:]+@[^\s@<>()",;:]+$/.test(addr)) return { list, invalid: addr };
    const key = addr.toLowerCase();
    if (seen.has(key)) continue;
    seen.add(key);
    list.push(addr);
  }
  return { list };
}

// The HTML report. Same-origin, not backendUrl(): src/middleware.ts proxies this
// exact path to the backend, so the report renders under trims.app and its own
// `?format=` links (Save as PDF, zip) stay there too.
function reportViewPath(id: string) {
  return `/api/reports/${encodeURIComponent(id)}/download`;
}

// The link to share. Report emails use the same one (reportOpenURL in
// report_fixes.go): the download path answers a bare 401 in any browser without
// a session, while /reports?open=<id> goes through sign-in and then opens it.
function reportShareLink(id: string) {
  const path = `/reports?open=${encodeURIComponent(id)}`;
  return typeof window === "undefined" ? path : `${window.location.origin}${path}`;
}

// The CSV is served as an attachment. Fetching it (rather than window.open)
// means a failure shows a message instead of a blank tab or a raw JSON error.
async function downloadReportData(report: { id: string; name: string }) {
  const res = await fetch(`${reportViewPath(report.id)}?format=zip`, { credentials: "include" });
  if (!res.ok) {
    const body = await res.json().catch(() => null);
    throw new Error(typeof body?.error === "string" && body.error ? body.error : "Couldn't download the CSV. Try again.");
  }
  const blob = await res.blob();
  const disposition = res.headers.get("Content-Disposition") || "";
  const fromHeader = /filename="?([^"]+)"?/i.exec(disposition)?.[1];
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = fromHeader || `${report.name.replace(/[^\w.-]+/g, "-") || "report"}.zip`;
  document.body.appendChild(a);
  a.click();
  a.remove();
  // Revoking straight after click() can cancel the download in Safari.
  setTimeout(() => URL.revokeObjectURL(url), 10_000);
}

function formatBytes(bytes?: number) {
  if (!bytes || bytes <= 0) return null;
  const units = ["B", "KB", "MB", "GB"];
  let v = bytes;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
  return `${v.toFixed(v >= 10 || i === 0 ? 0 : 1)} ${units[i]}`;
}

function statusMeta(status: string) {
  switch (status) {
    case "ready":
      return { label: "Ready", cls: "text-[var(--success)] border-[rgba(var(--success-rgb),0.3)] bg-[rgba(var(--success-rgb),0.1)]", busy: false };
    case "queued":
      return { label: "Queued", cls: "text-[var(--warning)] border-amber-500/30 bg-amber-500/10", busy: true };
    case "generating":
      return { label: "Generating", cls: "text-[var(--warning)] border-amber-500/30 bg-amber-500/10", busy: true };
    case "failed":
      return { label: "Failed", cls: "text-[var(--danger)] border-[rgba(var(--danger-rgb),0.3)] bg-[rgba(var(--danger-rgb),0.1)]", busy: false };
    default:
      return { label: status || "—", cls: "text-muted-foreground border-border", busy: false };
  }
}

function scheduleLabel(report: Report) {
  const s = report.parameters?.schedule;
  if (s && s !== "one-time") return s.charAt(0).toUpperCase() + s.slice(1);
  if (report.report_type === "scheduled") return "Scheduled";
  return "One-time";
}

// Report builder modal

function ReportBuilderModal({ children }: { children: React.ReactNode }) {
  const { user } = useAuth();
  const activeWorkspace = useWorkspaceStore((s) => s.activeWorkspace);
  const workspaceId = activeWorkspace?.id ?? "";
  const queryClient = useQueryClient();
  const [open, setOpen] = useState(false);
  const [isLoading, setIsLoading] = useState(false);

  const [name, setName] = useState("");
  const [dateRange, setDateRange] = useState("30d");
  const [schedule, setSchedule] = useState("one-time");
  const [format, setFormat] = useState("pdf");
  const [email, setEmail] = useState(user?.email || "");
  const [metrics, setMetrics] = useState<Record<string, boolean>>(
    Object.fromEntries(ALL_METRICS.map((m) => [m.id, true]))
  );
  // Shown next to the field, so the user can see which field is wrong.
  const [errors, setErrors] = useState<{ name?: string; metrics?: string; email?: string }>({});
  const nameRef = useRef<HTMLInputElement>(null);
  const metricsRef = useRef<HTMLDivElement>(null);
  const emailRef = useRef<HTMLInputElement>(null);

  const selectedMetrics = ALL_METRICS.filter((m) => metrics[m.id]).map((m) => m.id);
  const isScheduled = schedule !== "one-time";

  const reset = () => {
    setName(""); setDateRange("30d"); setSchedule("one-time"); setFormat("pdf");
    setEmail(user?.email || "");
    setMetrics(Object.fromEntries(ALL_METRICS.map((m) => [m.id, true])));
    setErrors({});
  };

  const handleCreate = async () => {
    if (!workspaceId) { toast.error("No workspace selected"); return; }
    const recipients = parseRecipients(email);
    const next: typeof errors = {};
    if (!name.trim()) next.name = "Enter a name for the report.";
    if (selectedMetrics.length === 0) next.metrics = "Pick at least one metric.";
    if (recipients.invalid) {
      next.email = `"${recipients.invalid}" is not a valid email address.`;
    } else if (recipients.list.length > MAX_RECIPIENTS) {
      next.email = `A report can go to at most ${MAX_RECIPIENTS} addresses.`;
    } else if (isScheduled && recipients.list.length === 0) {
      // The scheduler skips reports with no recipient, so this one would never arrive.
      next.email = "Scheduled reports are delivered by email. Add at least one address.";
    }
    setErrors(next);
    if (next.name) { nameRef.current?.focus(); return; }
    if (next.metrics) { metricsRef.current?.querySelector("button")?.focus(); return; }
    if (next.email) { emailRef.current?.focus(); return; }

    const sentTo = recipients.list.join(", ");
    setIsLoading(true);
    try {
      const res = await fetch(backendUrl("/api/reports"), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        credentials: "include",
        body: JSON.stringify({
          workspace_id: workspaceId,
          name: name.trim(),
          report_type: format === "csv" ? "analytics_export" : "performance",
          format,
          parameters: { date_range: dateRange, schedule, email: sentTo, metrics: selectedMetrics },
        }),
      });
      const data = await res.json().catch(() => ({}));
      if (!res.ok) {
        // Plan-gated: surface the global upgrade modal instead of a generic error.
        if (res.status === 403 && data?.code === "upgrade_required") {
          setOpen(false);
          triggerUpgrade({
            feature: data.feature || "advanced_analytics",
            requiredPlan: data.requiredPlan || "pro",
            message: data.error,
          });
          return;
        }
        // The server parses addresses more strictly than the shape check above;
        // its recipient errors belong next to the field too.
        if (res.status === 400 && typeof data?.error === "string" && /email/i.test(data.error)) {
          setErrors((p) => ({ ...p, email: data.error }));
          emailRef.current?.focus();
          return;
        }
        throw new Error(data.error || "Couldn't create the report. Try again.");
      }
      // Reports are built when opened, so a new one is ready at once. The server
      // says when it did not send the email (hourly per-workspace limit).
      if (data?.report?.email_skipped) {
        toast.warning("Report created, but not emailed", {
          description: data.report.email_skipped_reason || "Download it from this page instead.",
        });
      } else if (isScheduled) {
        toast.success("Scheduled report created", { description: `Sent ${schedule} to ${sentTo}.` });
      } else {
        toast.success("Report created", sentTo ? { description: `Emailing it to ${sentTo}.` } : undefined);
      }
      queryClient.invalidateQueries({ queryKey: ["reports", workspaceId] });
      setOpen(false);
      reset();
    } catch (error) {
      toast.error(error instanceof Error ? error.message : "Couldn't create the report. Try again.");
    } finally {
      setIsLoading(false);
    }
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(o) => {
        // A click outside while the request runs would close the form and lose it.
        if (!o && isLoading) return;
        setOpen(o);
        if (!o) reset();
        // The auth context can resolve after this component mounted.
        else if (!email && user?.email) setEmail(user.email);
      }}
    >
      <DialogTrigger asChild>{children}</DialogTrigger>
      <DialogContent className="sm:max-w-lg max-h-[90vh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle>Create a report</DialogTitle>
          <DialogDescription>
            Generate a one-time export or schedule a recurring analytics report.
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-5 py-2">
          <div className="space-y-2">
            <Label htmlFor="report-name">Report name</Label>
            <Input
              id="report-name"
              ref={nameRef}
              placeholder="e.g., Weekly Performance Report"
              value={name}
              onChange={(e) => {
                setName(e.target.value);
                if (errors.name) setErrors((p) => ({ ...p, name: undefined }));
              }}
              aria-invalid={!!errors.name}
              aria-describedby={errors.name ? "report-name-error" : undefined}
              autoFocus
            />
            {errors.name && <p id="report-name-error" className="text-[12px] text-[var(--danger)]">{errors.name}</p>}
          </div>

          <div className="grid gap-4 sm:grid-cols-2">
            <div className="space-y-2">
              <Label htmlFor="report-range">Date range</Label>
              <Select value={dateRange} onValueChange={setDateRange}>
                <SelectTrigger id="report-range"><SelectValue /></SelectTrigger>
                <SelectContent>
                  {DATE_RANGES.map((o) => (
                    <SelectItem key={o.value} value={o.value}>{o.label}</SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <div className="space-y-2">
              <Label htmlFor="report-schedule">Frequency</Label>
              <Select
                value={schedule}
                onValueChange={(v) => {
                  setSchedule(v);
                  if (errors.email) setErrors((p) => ({ ...p, email: undefined }));
                }}
              >
                <SelectTrigger id="report-schedule"><SelectValue /></SelectTrigger>
                <SelectContent>
                  {SCHEDULE_OPTIONS.map((o) => (
                    <SelectItem key={o.value} value={o.value}>{o.label}</SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          </div>

          <div className="space-y-2">
            <Label id="report-format-label">Format</Label>
            <div className="grid grid-cols-2 gap-2" role="group" aria-labelledby="report-format-label">
              {FORMAT_OPTIONS.map((o) => {
                const active = format === o.value;
                const Icon = o.value === "pdf" ? IconFileTypePdf : IconDownload;
                return (
                  <button
                    key={o.value}
                    type="button"
                    aria-pressed={active}
                    onClick={() => setFormat(o.value)}
                    className={cn(
                      "focus-ring flex items-start gap-2.5 rounded-lg border p-3 text-left transition-colors",
                      active
                        ? "border-[var(--brand)] bg-[rgba(var(--brand-rgb),0.05)] ring-1 ring-[rgba(var(--brand-rgb),0.2)]"
                        : "border-border hover:bg-muted/50"
                    )}
                  >
                    <Icon className={cn("h-5 w-5 shrink-0 mt-0.5", active ? "text-[var(--brand)]" : "text-muted-foreground")} />
                    <div>
                      <p className="text-sm font-medium">{o.label}</p>
                      <p className="text-[12px] text-muted-foreground leading-tight">{o.hint}</p>
                    </div>
                  </button>
                );
              })}
            </div>
          </div>

          <div className="space-y-2">
            <Label id="report-metrics-label">Metrics to include</Label>
            <div
              ref={metricsRef}
              className="grid grid-cols-2 gap-2"
              role="group"
              aria-labelledby="report-metrics-label"
              aria-describedby={errors.metrics ? "report-metrics-error" : undefined}
            >
              {ALL_METRICS.map((m) => {
                const active = metrics[m.id];
                return (
                  <button
                    key={m.id}
                    type="button"
                    aria-pressed={active}
                    onClick={() => {
                      setMetrics((prev) => ({ ...prev, [m.id]: !prev[m.id] }));
                      if (errors.metrics) setErrors((p) => ({ ...p, metrics: undefined }));
                    }}
                    className={cn(
                      "focus-ring flex items-center gap-2 rounded-md border px-3 py-2 text-sm text-left transition-colors",
                      active
                        ? "border-[rgba(var(--brand-rgb),0.4)] bg-[rgba(var(--brand-rgb),0.05)] text-[var(--text-100)]"
                        : "border-border text-muted-foreground hover:bg-muted/50"
                    )}
                  >
                    <span className={cn(
                      "flex h-4 w-4 shrink-0 items-center justify-center rounded-[4px] border",
                      active ? "border-[var(--brand)] bg-[var(--brand)] text-[var(--brand-ink)]" : "border-border"
                    )}>
                      {active && <IconChecks className="h-3 w-3" stroke={3} />}
                    </span>
                    {m.label}
                  </button>
                );
              })}
            </div>
            {errors.metrics && <p id="report-metrics-error" className="text-[12px] text-[var(--danger)]">{errors.metrics}</p>}
          </div>

          <div className="space-y-2">
            <Label htmlFor="report-email">Email report to {isScheduled ? "" : "(optional)"}</Label>
            <Input
              id="report-email"
              ref={emailRef}
              type="email"
              multiple
              autoComplete="email"
              placeholder="you@example.com"
              value={email}
              onChange={(e) => {
                setEmail(e.target.value);
                if (errors.email) setErrors((p) => ({ ...p, email: undefined }));
              }}
              aria-invalid={!!errors.email}
              aria-describedby="report-email-hint"
            />
            <p id="report-email-hint" className={cn("text-[12px]", errors.email ? "text-[var(--danger)]" : "text-muted-foreground")}>
              {errors.email ?? `Separate up to ${MAX_RECIPIENTS} addresses with commas.`}
            </p>
          </div>

          <div className="rounded-lg border border-border/60 bg-muted/30 p-3 text-xs text-muted-foreground">
            {/* Report emails carry the headline numbers and a link to the full
                report, not a PDF or CSV attachment (emailReportTo in internal/app/workers.go). */}
            {isScheduled ? (
              <>Runs <span className="text-[var(--text-200)] font-medium">{schedule}</span> and covers <span className="text-[var(--text-200)] font-medium">{RANGE_PHRASES[dateRange]}</span>. Each email has the headline numbers and a link to the full report.</>
            ) : (
              <>A one-time <span className="uppercase text-[var(--text-200)] font-medium">{format}</span> report covering <span className="text-[var(--text-200)] font-medium">{RANGE_PHRASES[dateRange]}</span>, ready as soon as you create it.{email.trim() ? " The email has the headline numbers and a link to the full report." : ""}</>
            )}
          </div>
        </div>

        <DialogFooter>
          <Button variant="outline" disabled={isLoading} onClick={() => { setOpen(false); reset(); }}>Cancel</Button>
          <Button
            className="bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]"
            onClick={handleCreate}
            disabled={isLoading}
          >
            {isLoading && <IconLoader2 className="h-4 w-4 mr-2 animate-spin" />}
            Create report
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

// Stat tile

function StatTile({ label, value, icon: Icon, accent }: {
  label: string; value: number | string; icon: React.ComponentType<{ className?: string }>; accent: string;
}) {
  return (
    <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)]">
      <CardContent className="p-4">
        <div className="flex items-center justify-between gap-2">
          <span className="text-[11px] font-medium uppercase tracking-[0.07em] leading-tight text-[var(--text-300)] min-w-0 flex-1">{label}</span>
          <Icon className={cn("h-4 w-4 shrink-0", accent)} />
        </div>
        <div className="mt-1.5 text-[22px] font-semibold tabular-nums leading-tight text-[var(--text-100)]">{value}</div>
      </CardContent>
    </Card>
  );
}

// Report card

function ReportCard({ report }: { report: Report }) {
  const [deleteDialogOpen, setDeleteDialogOpen] = useState(false);
  const [analyticsOpen, setAnalyticsOpen] = useState(false);
  const [downloading, setDownloading] = useState(false);
  const queryClient = useQueryClient();
  const viewsQuery = useQuery<ReportViewsResponse>({
    queryKey: ["report-views", report.id],
    queryFn: async () => {
      const res = await fetch(backendUrl(`/api/reports/${encodeURIComponent(report.id)}/views`), { credentials: "include" });
      if (!res.ok) throw new Error(res.status === 404 ? "Report analytics unavailable" : "Couldn't load report analytics");
      return res.json();
    },
    enabled: analyticsOpen,
  });
  const st = statusMeta(report.status);
  const isReady = report.status === "ready";
  const isPdf = (report.format || "").toLowerCase() === "pdf";
  const isZip = (report.format || "").toLowerCase() === "zip";
  const Icon = isPdf ? IconFileTypePdf : isZip ? IconDownload : IconFileTypeCsv;
  const size = formatBytes(report.file_size);
  const range = report.parameters?.date_range ? RANGE_LABELS[report.parameters.date_range] : null;
  const recipient = report.parameters?.email;
  const isRecurring = scheduleLabel(report) !== "One-time";

  // PDF reports download directly. ZIP reports download a bundle of analysis-ready CSV files.
  const handleDownload = async () => {
    if (!isReady) { toast.info("This report is still being prepared."); return; }
    if (isPdf) {
      window.open(`${reportViewPath(report.id)}?format=pdf`, "_blank", "noopener,noreferrer");
      return;
    }
    setDownloading(true);
    try {
      await downloadReportData(report);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Couldn't download the CSV. Try again.");
    } finally {
      setDownloading(false);
    }
  };

  const handleCopyLink = async () => {
    try {
      await navigator.clipboard.writeText(reportShareLink(report.id));
      toast.success("Link copied", { description: "Anyone with a TRIMS account can open it after signing in." });
    } catch { toast.error("Couldn't copy the link."); }
  };

  // No "Regenerate" action: reports are built each time they are opened.

  // Throws on failure so the confirmation dialog stays open for a retry.
  const handleDelete = async () => {
    let res: Response;
    try {
      res = await fetch(backendUrl(`/api/reports/${report.id}`), { method: "DELETE", credentials: "include" });
    } catch {
      toast.error("Couldn't delete the report. Check your connection and try again.");
      throw new Error("network");
    }
    if (!res.ok) {
      const body = await res.json().catch(() => null);
      toast.error(typeof body?.error === "string" && body.error ? body.error : "Couldn't delete the report. Try again.");
      throw new Error("delete failed");
    }
    toast.success("Report deleted");
    await queryClient.invalidateQueries({ queryKey: ["reports"] });
  };

  return (
    <>
      <Card className="group overflow-hidden rounded-2xl border-[var(--border-subtle)] bg-[var(--bg-elevated)] shadow-[0_1px_2px_rgba(0,0,0,0.03)] transition-all hover:-translate-y-0.5 hover:border-[var(--border-default)] hover:shadow-[0_10px_30px_-20px_rgba(0,0,0,0.25)]">
        <CardContent className="p-4 sm:p-5">
          <div className="flex items-start justify-between gap-2">
            <div className="flex items-start gap-3 min-w-0">
              <div className={cn(
                "flex h-10 w-10 shrink-0 items-center justify-center rounded-lg",
                isPdf ? "bg-rose-500/10 text-[var(--danger)]" : "bg-emerald-500/10 text-[var(--success)]"
              )}>
                <Icon className="h-5 w-5" />
              </div>
              <div className="min-w-0">
                <h3 className="text-sm font-medium truncate" title={report.name}>{report.name}</h3>
                <div className="mt-1 flex flex-wrap items-center gap-1.5">
                  <Badge variant="outline" className="text-[11px] gap-1">
                    {isRecurring && <IconCalendarTime className="h-2.5 w-2.5" />}
                    {scheduleLabel(report)}
                  </Badge>
                  <Badge variant="secondary" className="text-[11px] uppercase">{report.format}</Badge>
                </div>
              </div>
            </div>

            <div className="flex items-center gap-1.5 shrink-0">
              <Badge variant="outline" className={cn("text-[11px] gap-1", st.cls)}>
                {st.busy && <IconLoader2 className="h-2.5 w-2.5 animate-spin" />}
                {st.label}
              </Badge>
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  {/* Hover-only on desktop pointers; always visible on touch screens and while
                      focused, with a name for screen readers. */}
                  <Button
                    variant="ghost"
                    size="icon"
                    aria-label={`Actions for ${report.name}`}
                    className="h-8 w-8 transition-opacity md:opacity-0 md:group-hover:opacity-100 md:group-focus-within:opacity-100 md:data-[state=open]:opacity-100 [@media(hover:none)]:opacity-100"
                  >
                    <IconDots className="h-4 w-4" />
                  </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end" className="w-48">
                  <DropdownMenuItem className="gap-2 text-xs" onClick={() => { void handleDownload(); }} disabled={!isReady || downloading}>
                    {isPdf ? <IconExternalLink className="h-3.5 w-3.5" /> : <IconDownload className="h-3.5 w-3.5" />}
                    {isPdf ? "Download PDF" : "Download ZIP"}
                  </DropdownMenuItem>
                  <DropdownMenuItem className="gap-2 text-xs" onClick={handleCopyLink} disabled={!isReady}>
                    <IconLink className="h-3.5 w-3.5" /> Copy link
                  </DropdownMenuItem>
                  <DropdownMenuItem className="gap-2 text-xs" onClick={() => setAnalyticsOpen(true)}>
                    <IconEye className="h-3.5 w-3.5" /> View analytics
                  </DropdownMenuItem>
                  <DropdownMenuSeparator />
                  <DropdownMenuItem className="gap-2 text-xs text-[var(--danger)] focus:text-[var(--danger)]" onClick={() => setDeleteDialogOpen(true)}>
                    <IconTrash className="h-3.5 w-3.5" /> Delete
                  </DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenu>
            </div>
          </div>

          {/* Meta */}
          <div className="mt-3 flex flex-wrap items-center gap-x-3 gap-y-1 text-[12px] text-muted-foreground">
            <span className="inline-flex items-center gap-1">
              <IconClock className="h-3 w-3" />
              {formatDistanceToNow(new Date(report.created_at), { addSuffix: true })}
            </span>
            {range && <span className="inline-flex items-center gap-1"><IconCalendarTime className="h-3 w-3" />{range}</span>}
            {size && <span>{size}</span>}
            {recipient && (
              <span className="inline-flex items-center gap-1 truncate max-w-[160px]" title={recipient}>
                <IconMail className="h-3 w-3 shrink-0" /><span className="truncate">{recipient}</span>
              </span>
            )}
          </div>

          {/* Action row */}
          <div className="mt-3 pt-3 border-t border-border/50">
            <Button
              size="sm"
              variant={isReady ? "default" : "outline"}
              className={cn("w-full gap-1.5", isReady && "bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]")}
              onClick={() => { void handleDownload(); }}
              disabled={!isReady || downloading}
            >
              {st.busy ? (
                <><IconLoader2 className="h-3.5 w-3.5 animate-spin" /> Preparing…</>
              ) : downloading ? (
                <><IconLoader2 className="h-3.5 w-3.5 animate-spin" /> Downloading…</>
              ) : isPdf ? (
                <><IconDownload className="h-3.5 w-3.5" /> Download PDF</>
              ) : (
                <><IconDownload className="h-3.5 w-3.5" /> Download data (ZIP)</>
              )}
            </Button>
          </div>
        </CardContent>
      </Card>

      <Dialog open={analyticsOpen} onOpenChange={setAnalyticsOpen}>
        <DialogContent className="sm:max-w-2xl max-h-[85vh] overflow-hidden">
          <DialogHeader>
            <DialogTitle>Report analytics</DialogTitle>
            <DialogDescription>
              Signed-in users who opened {report.name}.
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-4">
            <div className="grid grid-cols-2 gap-3 sm:grid-cols-3">
              <Card className="border-[var(--border-subtle)] bg-[var(--bg-elevated)]">
                <CardContent className="p-4">
                  <p className="text-[11px] uppercase tracking-wide text-[var(--text-300)]">Total views</p>
                  <p className="mt-1 text-2xl font-semibold text-[var(--text-100)]">{viewsQuery.data?.total ?? 0}</p>
                </CardContent>
              </Card>
              <Card className="border-[var(--border-subtle)] bg-[var(--bg-elevated)]">
                <CardContent className="p-4">
                  <p className="text-[11px] uppercase tracking-wide text-[var(--text-300)]">Unique viewers</p>
                  <p className="mt-1 text-2xl font-semibold text-[var(--text-100)]">{viewsQuery.data?.uniqueViewers ?? 0}</p>
                </CardContent>
              </Card>
              <Card className="col-span-2 border-[var(--border-subtle)] bg-[var(--bg-elevated)] sm:col-span-1">
                <CardContent className="p-4">
                  <p className="text-[11px] uppercase tracking-wide text-[var(--text-300)]">Last viewed</p>
                  <p className="mt-1 text-sm font-medium text-[var(--text-100)]">
                    {viewsQuery.data?.lastViewedAt
                      ? formatDistanceToNow(new Date(viewsQuery.data.lastViewedAt), { addSuffix: true })
                      : "No views yet"}
                  </p>
                </CardContent>
              </Card>
            </div>

            <div className="max-h-[360px] overflow-y-auto rounded-xl border border-[var(--border-subtle)]">
              {viewsQuery.isLoading ? (
                <div className="p-5"><Skeleton className="h-12 w-full" /></div>
              ) : viewsQuery.isError ? (
                <p className="p-5 text-sm text-[var(--text-300)]">
                  {viewsQuery.error instanceof Error ? viewsQuery.error.message : "Couldn't load report views"}
                </p>
              ) : (viewsQuery.data?.views.length ?? 0) === 0 ? (
                <p className="p-8 text-center text-sm text-[var(--text-300)]">No one has opened this report yet.</p>
              ) : (
                <div className="divide-y divide-[var(--border-subtle)]">
                  {viewsQuery.data?.views.map((view) => (
                    <div key={view.id} className="flex items-start justify-between gap-3 px-4 py-3">
                      <div className="min-w-0">
                        <p className="truncate text-sm font-medium text-[var(--text-100)]">
                          {view.viewerName || view.viewerEmail || "TRIMS member"}
                        </p>
                        {view.viewerEmail && (
                          <p className="truncate text-xs text-[var(--text-300)]">{view.viewerEmail}</p>
                        )}
                      </div>
                      <div className="shrink-0 text-right">
                        <Badge variant="secondary" className="text-[10px] uppercase">{view.format}</Badge>
                        <p className="mt-1 text-[11px] text-[var(--text-300)]">
                          {formatDistanceToNow(new Date(view.viewedAt), { addSuffix: true })}
                        </p>
                      </div>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </div>
        </DialogContent>
      </Dialog>

      <ConfirmationDialog
        open={deleteDialogOpen}
        onOpenChange={setDeleteDialogOpen}
        title="Delete report"
        description={
          isRecurring
            ? `Delete "${report.name}"? Its scheduled emails stop too. This can't be undone.`
            : `Delete "${report.name}"? This can't be undone.`
        }
        confirmLabel="Delete"
        variant="destructive"
        onConfirm={handleDelete}
      />
    </>
  );
}

// "New report" trigger that pre-emptively shows the upgrade modal (instead of the
// builder) for users whose plan doesn't include reports.
function NewReportButton({ label = "New Report", className, iconOnlyOnMobile = true }: {
  label?: string; className?: string; iconOnlyOnMobile?: boolean;
}) {
  const canReports = useFeature("advanced_analytics");
  const openUpgrade = useUpgrade();
  const base = cn("h-9 gap-1.5 bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)] font-medium px-3 shrink-0", className);
  // In the header the label is hidden on phones. It is visually hidden, not
  // removed, so the icon-only button still has a name for screen readers.
  const labelCls = iconOnlyOnMobile ? "sr-only sm:not-sr-only" : undefined;

  if (!canReports) {
    return (
      <Button className={base} onClick={() => openUpgrade({ feature: "advanced_analytics", requiredPlan: "pro" })}>
        <IconPlus className="h-4 w-4" />
        <span className={labelCls}>{label}</span>
        <ProBadge tone="onBrand" className="ml-1" />
      </Button>
    );
  }
  return (
    <ReportBuilderModal>
      <Button className={base}>
        <IconPlus className="h-4 w-4" />
        <span className={labelCls}>{label}</span>
      </Button>
    </ReportBuilderModal>
  );
}

export default function ReportsPage() {
  const activeWorkspace = useWorkspaceStore((s) => s.activeWorkspace);
  const workspaceId = activeWorkspace?.id ?? "";

  const [search, setSearch] = useState("");
  // The status filter is gone: the server creates every report as "ready" and
  // nothing sets "failed", so its other options could never match a report.
  const [formatFilter, setFormatFilter] = useState("all");

  const { data: reports, isLoading, isError, isFetching, refetch } = useQuery<Report[]>({
    queryKey: ["reports", workspaceId],
    queryFn: async () => {
      const res = await fetch(backendUrl(`/api/reports?workspace=${encodeURIComponent(workspaceId)}`), { credentials: "include" });
      if (!res.ok) throw new Error("Failed to fetch reports");
      const data = await res.json();
      const list = data.reports ?? data;
      return Array.isArray(list) ? list : [];
    },
    enabled: !!workspaceId,
    // Poll while any report is still generating so the status flips to "ready" live.
    refetchInterval: (query) => {
      const list = (query.state.data as Report[] | undefined) ?? [];
      return list.some((r) => r.status === "queued" || r.status === "generating") ? 3500 : false;
    },
  });

  const all = reports ?? [];

  // Report emails and copied links point at /reports?open=<id> (reportOpenURL in
  // report_fixes.go), but this page ignored the parameter, so "Open full report"
  // landed on the list. Once the list has loaded, go to the report itself.
  const [openId, setOpenId] = useQueryState("open");
  useEffect(() => {
    if (!openId) return;
    const href = reportViewPath(openId);
    // Drop ?open first, then open by report ID. The backend allows any signed-in
    // account to open a shared report and records the authenticated viewer.
    void setOpenId(null).then(() => window.location.assign(href));
  }, [openId, setOpenId]);

  const stats = useMemo(() => ({
    total: all.length,
    ready: all.filter((r) => r.status === "ready").length,
    scheduled: all.filter((r) => r.report_type === "scheduled" || (r.parameters?.schedule && r.parameters.schedule !== "one-time")).length,
    thisMonth: all.filter((r) => { try { return isThisMonth(new Date(r.created_at)); } catch { return false; } }).length,
  }), [all]);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return all.filter((r) => {
      if (q && !r.name.toLowerCase().includes(q)) return false;
      if (formatFilter !== "all" && (r.format || "").toLowerCase() !== formatFilter) return false;
      return true;
    });
  }, [all, search, formatFilter]);

  const hasReports = all.length > 0;
  const isFiltering = search.trim() !== "" || formatFilter !== "all";
  // A failed load says so instead of "No reports yet", which would invite people
  // to rebuild reports they already have. A list that loaded before stays shown.
  const loadFailed = isError && !reports;
  // Before the workspace is known the query is disabled and isLoading is false;
  // that gap also showed "No reports yet".
  const showSkeleton = isLoading || (!workspaceId && !reports);

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex items-end justify-between gap-3">
        <div className="min-w-0">
          <h1 className="hidden md:block text-2xl font-bold tracking-tight">Reports</h1>
          <p className="hidden md:block text-sm text-[var(--text-300)] mt-1">
            Generate and schedule analytics exports for your links.
          </p>
        </div>
        <NewReportButton />
      </div>

      {/* Stats */}
      {hasReports && (
        <div className="grid gap-3 grid-cols-2 lg:grid-cols-4">
          <StatTile label="Total Reports" value={stats.total} icon={IconReportAnalytics} accent="text-[var(--brand)]" />
          <StatTile label="Ready" value={stats.ready} icon={IconChecks} accent="text-[var(--success)]" />
          {/* var(--accent) is an HSL triplet from the shadcn block, not a colour. */}
          <StatTile label="Scheduled" value={stats.scheduled} icon={IconCalendarTime} accent="text-[rgb(var(--accent-rgb))]" />
          <StatTile label="This Month" value={stats.thisMonth} icon={IconClock} accent="text-[rgb(var(--accent-rgb))]" />
        </div>
      )}

      {/* Toolbar */}
      {hasReports && (
        <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
          <div className="relative w-full sm:max-w-xs">
            <IconSearch className="absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-[var(--text-300)]" aria-hidden="true" />
            <Input
              type="search"
              aria-label="Search reports by name"
              placeholder="Search reports…"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              className="pl-9 pr-8 h-9 bg-[var(--bg-elevated)] border-[var(--border-subtle)] [&::-webkit-search-cancel-button]:hidden"
            />
            {search && (
              <button type="button" onClick={() => setSearch("")} aria-label="Clear search"
                className="focus-ring absolute right-2.5 top-1/2 -translate-y-1/2 rounded text-[var(--text-300)] hover:text-[var(--text-100)]">
                <IconX className="h-3.5 w-3.5" />
              </button>
            )}
          </div>
          <div className="flex items-center gap-2">
            <Select value={formatFilter} onValueChange={setFormatFilter}>
              <SelectTrigger aria-label="Filter by format" className="h-9 flex-1 sm:w-[120px] sm:flex-initial"><SelectValue /></SelectTrigger>
              <SelectContent>
                <SelectItem value="all">All formats</SelectItem>
                <SelectItem value="pdf">PDF</SelectItem>
                <SelectItem value="zip">Data ZIP</SelectItem>
              </SelectContent>
            </Select>
          </div>
        </div>
      )}

      {/* List */}
      {showSkeleton ? (
        <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3" aria-busy="true" aria-label="Loading reports">
          {Array.from({ length: 3 }).map((_, i) => (
            <Card key={i}>
              <CardContent className="p-4">
                <div className="flex items-start gap-3">
                  <Skeleton className="h-10 w-10 rounded-lg" />
                  <div className="space-y-2 flex-1">
                    <Skeleton className="h-4 w-32" />
                    <Skeleton className="h-3 w-24" />
                  </div>
                </div>
                <Skeleton className="h-8 w-full mt-4" />
              </CardContent>
            </Card>
          ))}
        </div>
      ) : loadFailed ? (
        <div role="alert">
          <EmptyState
            icon={IconAlertTriangle}
            title="Couldn't load your reports"
            description="Check your connection and try again. Your reports and their schedules are not affected."
            actionLabel={isFetching ? "Retrying…" : "Try again"}
            actionIcon={IconRefresh}
            onAction={() => { void refetch(); }}
          />
        </div>
      ) : !hasReports ? (
        <EmptyState
          variant="default"
          title="No reports yet"
          description="Create scheduled or one-time reports to track your link performance over time."
        >
          <NewReportButton label="Create your first report" className="mt-2" iconOnlyOnMobile={false} />
        </EmptyState>
      ) : filtered.length === 0 ? (
        <div className="flex flex-col items-center justify-center py-16 text-center">
          <div className="h-10 w-10 rounded-full bg-[var(--bg-overlay)] flex items-center justify-center mb-3">
            <IconListSearch className="h-4 w-4 text-[var(--text-300)]" />
          </div>
          <p className="text-sm font-medium">No reports match your filters</p>
          <p className="text-xs text-[var(--text-300)] mt-1">Try adjusting your search or filters.</p>
          {isFiltering && (
            <Button variant="outline" size="sm" className="mt-4"
              onClick={() => { setSearch(""); setFormatFilter("all"); }}>
              Clear filters
            </Button>
          )}
        </div>
      ) : (
        <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
          {filtered.map((report) => (
            <ReportCard key={report.id} report={report} />
          ))}
        </div>
      )}
    </div>
  );
}
