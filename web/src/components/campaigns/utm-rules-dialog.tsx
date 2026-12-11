"use client";

// Workspace UTM naming rules. Without them every team member spells "newsletter"
// their own way and the campaign reports split one source into five.
//
// Anyone can read the rules; saving needs an admin, which the API enforces.
//
// One wide box, like the link creation box: a card per UTM field, side by side, each
// saying in words what its rule does and letting you try a value against it before
// saving.

import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  IconAdjustmentsHorizontal, IconCircleCheck, IconCircleDot, IconCircleX, IconCode, IconLoader2,
} from "@tabler/icons-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { cn } from "@/lib/utils";
import { api } from "@/lib/api";
import type { UTMField, UTMRule } from "@/lib/api";
import { RE2_ONLY_SYNTAX, errorText } from "./campaign-shared";

const FIELDS: Array<{ field: UTMField; label: string; question: string; examples: string[] }> = [
  { field: "utm_source", label: "Source", question: "Where do visitors come from?", examples: ["google", "newsletter", "linkedin"] },
  { field: "utm_medium", label: "Medium", question: "How do they reach you?", examples: ["cpc", "email", "social"] },
  { field: "utm_campaign", label: "Campaign", question: "Which campaign is it?", examples: ["spring_sale", "launch_2026"] },
];

// The usual shapes, so nobody has to write a regular expression for the common rule.
const PATTERN_PRESETS = [
  { label: "lowercase_underscores", pattern: "[a-z0-9_]+" },
  { label: "lowercase-dashes", pattern: "[a-z0-9-]+" },
];

interface Row { field: UTMField; allowed: string; pattern: string; required: boolean; test: string }

function toRows(rules: UTMRule[] | undefined): Row[] {
  return FIELDS.map(({ field }) => {
    const r = rules?.find((x) => x.field === field);
    return {
      field, allowed: (r?.allowedValues ?? []).join(", "), pattern: r?.pattern ?? "",
      required: r?.required ?? false, test: "",
    };
  });
}

/** The allowed values as typed: comma separated, trimmed, without repeats. */
function splitAllowed(s: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const v of s.split(",").map((x) => x.trim()).filter(Boolean)) {
    const k = v.toLowerCase();
    if (!seen.has(k)) { seen.add(k); out.push(v); }
  }
  return out;
}

// The server compiles patterns with Go's RE2 (compileUTMPattern in
// campaigns_core.go), which has no lookarounds or backreferences. JavaScript's
// RegExp accepts both, so check for them here to say so under the field.
function patternProblem(pattern: string): string | null {
  const p = pattern.trim();
  if (!p) return null;
  if (/\(\?<?[=!]/.test(p)) return "Lookarounds like (?=…) aren't supported.";
  if (/\\[1-9]|\\k</.test(p)) return "Backreferences like \\1 aren't supported.";
  // Valid RE2 that JavaScript can't compile, like (?i); the server checks it on save.
  if (RE2_ONLY_SYNTAX.test(p)) return null;
  try { new RegExp(p); } catch { return "This isn't a valid regular expression."; }
  return null;
}

/**
 * What the server would say about one value. Mirrors checkUTMRule in
 * campaigns_core.go: allowed values ignore case, and the pattern must match the
 * whole value.
 */
function tryValue(r: Row, value: string): { tone: "ok" | "bad" | "unknown"; message: string } | null {
  const v = value.trim();
  if (!v) return null;
  const allowed = splitAllowed(r.allowed);
  if (allowed.length && !allowed.some((a) => a.toLowerCase() === v.toLowerCase())) {
    return { tone: "bad", message: "Refused: it isn't one of the allowed values." };
  }
  const p = r.pattern.trim();
  if (p && !patternProblem(p)) {
    if (RE2_ONLY_SYNTAX.test(p)) {
      return { tone: "unknown", message: "This pattern can only be checked by the server, when a link or campaign is saved." };
    }
    try {
      if (!new RegExp(`^(?:${p})$`).test(v)) return { tone: "bad", message: "Refused: it doesn't match the pattern." };
    } catch {
      /* patternProblem already reports it */
    }
  }
  return { tone: "ok", message: "Accepted." };
}

/** The rule in one plain sentence. */
function describe(r: Row): string {
  const parts: string[] = [];
  parts.push(r.required ? "Campaigns must fill it in" : "Can be left empty");
  const allowed = splitAllowed(r.allowed);
  if (allowed.length) parts.push(`only ${allowed.length} allowed value${allowed.length === 1 ? "" : "s"}`);
  if (r.pattern.trim()) parts.push("must match the pattern");
  if (!allowed.length && !r.pattern.trim()) parts.push("any value is accepted");
  return parts.join(", ") + ".";
}

export function UTMRulesDialog({ open, onOpenChange, workspaceId }: {
  open: boolean; onOpenChange: (o: boolean) => void; workspaceId: string;
}) {
  const queryClient = useQueryClient();
  const key = ["utm-rules", workspaceId];
  const { data, isLoading, isError, error, refetch, isFetching } = useQuery({
    queryKey: key,
    queryFn: () => api.utmRules.get(workspaceId),
    enabled: open && !!workspaceId,
  });
  const [rows, setRows] = useState<Row[]>(toRows(undefined));
  // Seed the form once per opening, from loaded rules only. Seeding from
  // `undefined` after a failed load showed blank rules, and Save then replaced the
  // workspace's real rules with nothing. Re-seeding on every refetch also wiped
  // whatever was being typed when the window regained focus.
  const [seeded, setSeeded] = useState(false);
  useEffect(() => {
    if (!open) { setSeeded(false); return; }
    if (!seeded && data) { setRows(toRows(data.rules)); setSeeded(true); }
  }, [open, data, seeded]);
  const ready = seeded && !!data;
  const patternErrors = rows.map((r) => patternProblem(r.pattern));
  const hasPatternError = patternErrors.some(Boolean);

  const save = useMutation({
    mutationFn: () => {
      if (hasPatternError) throw new Error("Fix the highlighted patterns first.");
      return api.utmRules.put(workspaceId, rows.map((r) => ({
        field: r.field,
        allowedValues: splitAllowed(r.allowed),
        pattern: r.pattern.trim(),
        required: r.required,
      })));
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: key });
      toast.success("UTM rules saved");
      onOpenChange(false);
    },
    onError: (err) => toast.error(errorText(err, "Couldn't save UTM rules.")),
  });

  const update = (i: number, patch: Partial<Row>) =>
    setRows((prev) => prev.map((r, j) => (j === i ? { ...r, ...patch } : r)));

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="w-[calc(100%-2rem)] sm:max-w-[980px] max-h-[92vh] overflow-y-auto scrollbar-thin bg-[var(--bg-base)] border-[var(--border-subtle)]">
        <DialogHeader className="pb-0 pr-8">
          <DialogTitle className="flex items-center gap-2 text-[15px] font-semibold tracking-tight">
            <IconAdjustmentsHorizontal className="h-4 w-4 text-[var(--text-300)]" aria-hidden />
            UTM rules
          </DialogTitle>
          <DialogDescription className="text-[12.5px] text-[var(--text-300)]">
            Keep everyone&apos;s UTM names the same, so one source doesn&apos;t split into five in your reports.
            Rules are checked whenever a link or campaign is created or edited.
          </DialogDescription>
        </DialogHeader>

        {/* The three kinds of rule, in words, before the forms that set them. */}
        <div className="grid gap-2 rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-3 sm:grid-cols-3">
          {[
            { icon: IconCircleCheck, title: "Allowed values", text: "Only these words are accepted. Capital letters don't matter." },
            { icon: IconCode, title: "Pattern", text: "The whole value must have this shape, like lowercase with underscores." },
            { icon: IconCircleDot, title: "Required", text: "A campaign can't be saved with this field empty. Single links may skip it." },
          ].map(({ icon: Icon, title, text }) => (
            <div key={title} className="flex min-w-0 items-start gap-2.5">
              <span className="flex h-7 w-7 shrink-0 items-center justify-center rounded-[8px] border border-[var(--border-subtle)] bg-[var(--bg-overlay)]">
                <Icon size={14} stroke={1.75} className="text-[var(--text-200)]" aria-hidden />
              </span>
              <div className="min-w-0">
                <p className="text-[12.5px] font-semibold text-[var(--text-100)]">{title}</p>
                <p className="text-[12px] leading-snug text-[var(--text-300)]">{text}</p>
              </div>
            </div>
          ))}
        </div>

        {isError && !data ? (
          <div role="alert" className="flex flex-col items-center gap-3 py-8 text-center">
            <p className="text-sm font-medium text-[var(--text-100)]">Couldn&apos;t load the current rules.</p>
            {error instanceof Error && error.message && (
              <p className="max-w-sm text-xs text-[var(--text-300)]">{error.message}</p>
            )}
            <Button variant="outline" size="sm" onClick={() => refetch()} disabled={isFetching}>
              {isFetching && <IconLoader2 size={14} className="mr-1.5 animate-spin" />}Retry
            </Button>
          </div>
        ) : isLoading || !ready ? (
          <div className="flex justify-center py-12"><IconLoader2 className="h-5 w-5 animate-spin text-[var(--text-300)]" /></div>
        ) : (
          <div className="grid gap-3 md:grid-cols-3">
            {FIELDS.map(({ field, label, question, examples }, i) => {
              const r = rows[i];
              const patternError = patternErrors[i];
              const allowed = splitAllowed(r.allowed);
              const result = tryValue(r, r.test);
              return (
                <fieldset key={field}
                  className="flex min-w-0 flex-col gap-3 rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4 shadow-[0_1px_2px_rgba(0,0,0,0.04)]">
                  {/* The legend must be the fieldset's first child to name the group. */}
                  <legend className="sr-only">{label}</legend>
                  <div className="flex items-start justify-between gap-2">
                    <div className="min-w-0">
                      <p aria-hidden="true" className="flex items-baseline gap-1.5 text-[14px] font-semibold text-[var(--text-100)]">
                        {label}
                        <code className="font-mono text-[11px] font-normal text-[var(--text-300)]">{field}</code>
                      </p>
                      <p className="text-[12px] text-[var(--text-300)]">{question}</p>
                    </div>
                    <label className="flex shrink-0 items-center gap-2 text-[12px] text-[var(--text-200)]">
                      Required
                      <Switch checked={r.required} onCheckedChange={(c) => update(i, { required: c })}
                        aria-label={`${label} is required`} />
                    </label>
                  </div>

                  <div className="space-y-1.5">
                    <Label htmlFor={`utm-allowed-${field}`} className="text-[12px] font-medium text-[var(--text-200)]">Allowed values</Label>
                    <Input id={`utm-allowed-${field}`} value={r.allowed} placeholder={`e.g. ${examples.join(", ")}`}
                      className="h-9 text-base sm:text-[13px]" onChange={(e) => update(i, { allowed: e.target.value })} />
                    {allowed.length > 0 ? (
                      <div className="flex flex-wrap gap-1">
                        {allowed.slice(0, 12).map((v) => (
                          <span key={v} className="rounded-full border border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-2 py-px text-[11px] text-[var(--text-200)]">
                            {v}
                          </span>
                        ))}
                        {allowed.length > 12 && <span className="text-[11px] text-[var(--text-300)]">+{allowed.length - 12}</span>}
                      </div>
                    ) : (
                      <p className="text-[11.5px] text-[var(--text-300)]">Separate with commas. Empty means any value.</p>
                    )}
                  </div>

                  <div className="space-y-1.5">
                    <Label htmlFor={`utm-pattern-${field}`} className="text-[12px] font-medium text-[var(--text-200)]">Pattern</Label>
                    <Input id={`utm-pattern-${field}`} value={r.pattern} placeholder="e.g. [a-z0-9_]+"
                      aria-invalid={!!patternError}
                      aria-describedby={patternError ? `utm-pattern-${field}-error` : undefined}
                      className="h-9 font-mono text-base sm:text-[12px]" onChange={(e) => update(i, { pattern: e.target.value })} />
                    <div className="flex flex-wrap items-center gap-1">
                      {PATTERN_PRESETS.map((p) => (
                        <button key={p.pattern} type="button" aria-pressed={r.pattern.trim() === p.pattern}
                          onClick={() => update(i, { pattern: r.pattern.trim() === p.pattern ? "" : p.pattern })}
                          className={cn(
                            "rounded-full border px-2 py-px font-mono text-[11px] transition-colors",
                            r.pattern.trim() === p.pattern
                              ? "border-[var(--text-200)] bg-[var(--bg-overlay)] text-[var(--text-100)]"
                              : "border-[var(--border-subtle)] text-[var(--text-300)] hover:bg-[var(--bg-overlay)] hover:text-[var(--text-100)]",
                          )}>
                          {p.label}
                        </button>
                      ))}
                    </div>
                    {patternError && (
                      <p id={`utm-pattern-${field}-error`} role="alert" className="text-[12px] text-[var(--danger)]">{patternError}</p>
                    )}
                  </div>

                  <div className="mt-auto space-y-1.5 rounded-[var(--r-md)] border border-dashed border-[var(--border-subtle)] bg-[var(--bg-base)] p-2.5">
                    <Label htmlFor={`utm-test-${field}`} className="text-[12px] font-medium text-[var(--text-200)]">Try a value</Label>
                    <Input id={`utm-test-${field}`} value={r.test} placeholder={examples[0]}
                      className="h-8 text-base sm:text-[13px]" onChange={(e) => update(i, { test: e.target.value })} />
                    {result ? (
                      <p role="status" className={cn("flex items-center gap-1.5 text-[12px] font-medium",
                        result.tone === "ok" ? "text-emerald-600"
                          : result.tone === "bad" ? "text-[var(--danger)]" : "text-[var(--text-300)]")}>
                        {result.tone === "ok" && <IconCircleCheck size={14} stroke={1.75} className="shrink-0" aria-hidden />}
                        {result.tone === "bad" && <IconCircleX size={14} stroke={1.75} className="shrink-0" aria-hidden />}
                        {result.message}
                      </p>
                    ) : (
                      <p className="text-[11.5px] text-[var(--text-300)]">{describe(r)}</p>
                    )}
                  </div>
                </fieldset>
              );
            })}
          </div>
        )}

        <DialogFooter className="items-center gap-2 border-t border-[var(--border-subtle)] pt-4 sm:justify-between sm:gap-0">
          <p className="text-[12px] text-[var(--text-300)]">Only workspace admins and owners can save rules.</p>
          <div className="flex gap-2">
            <Button variant="outline" onClick={() => onOpenChange(false)}>Cancel</Button>
            <Button onClick={() => save.mutate()} disabled={save.isPending || !ready || hasPatternError}
              className="bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]">
              {save.isPending && <IconLoader2 size={14} className="mr-1.5 animate-spin" />}Save rules
            </Button>
          </div>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
