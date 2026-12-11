"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useRouter } from "next/navigation";
import { AnimatePresence, motion } from "framer-motion";
import { useMutation, useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  IconArrowLeft, IconArrowRight, IconCheck,
  IconCopy, IconExternalLink, IconLink, IconLoader2, IconLock, IconPlus, IconSparkles,
  IconTrash, IconUpload, IconUsers, IconX,
} from "@tabler/icons-react";
import { api, ApiError, type CreateLinkResponse } from "@/lib/api";
import { useAppStore } from "@/lib/store";
import { LogoMark } from "@/components/brand/logo";
// "example.com" -> "https://example.com", so a link typed the usual way does not
// hit the server's scheme error.
import { withScheme } from "@/components/marketing/with-scheme";
import { useAuth } from "@/lib/auth-context";
import { useFeatureAccess } from "@/lib/hooks/use-plan-features";
import { useUpgrade } from "@/components/billing/premium-lock";
import { clearPendingNext, getPendingNext, isInvitePath } from "@/lib/pending-next";
import { cn } from "@/lib/utils";

// Shares the editorial language of the marketing site and auth screens (Fraunces
// display face, ink-black canvas, single accent).
const serif = { fontFamily: "var(--font-jakarta), ui-sans-serif, system-ui" } as const;

// Palette comes from the app's design tokens rather than a bespoke set, so this
// screen uses the same cool neutrals as the rest of the product.
//
// Kept as named constants because they are consumed in inline style objects,
// which accept var(). Anything that needs a translucent brand tint uses
// --brand-subtle rather than a hand-mixed rgba, so it tracks the brand colour.
const INK = "var(--bg-base)";
const PANEL = "var(--bg-elevated)";
const FIELD = "var(--bg-overlay)";
const LINE = "var(--border-default)";
const TEXT = "var(--text-100)";
const MUTED = "var(--text-200)";
const FAINT = "var(--text-300)";
const BRAND = "var(--brand)";
const BRAND_TINT = "var(--brand-subtle)";

const INPUT =
  "w-full rounded-xl border border-[var(--border-default)] bg-[var(--bg-overlay)] px-3.5 py-3 text-[15px] text-[var(--text-100)] placeholder:text-[var(--text-400)] outline-none transition-all focus:border-[var(--brand)] focus:ring-2 focus:ring-[rgba(var(--brand-rgb),0.15)] disabled:opacity-50";
const LABEL = "text-[13px] font-semibold text-[var(--text-100)]";
const HINT = "text-[12px] text-[var(--text-300)] leading-relaxed";
const BTN_PRIMARY =
  "inline-flex items-center justify-center gap-2 rounded-xl bg-[var(--brand)] px-5 py-3 text-[15px] font-semibold text-[var(--brand-ink)] transition-all hover:bg-[var(--brand-hover)] active:scale-[0.99] disabled:opacity-40";
const BTN_GHOST =
  "inline-flex items-center justify-center gap-2 rounded-xl px-4 py-3 text-[15px] font-medium text-[var(--text-200)] transition-colors hover:bg-[rgba(var(--wash-rgb),0.04)] hover:text-[var(--text-100)] disabled:opacity-40";
const BTN_OUTLINE =
  "inline-flex items-center justify-center gap-2 rounded-xl border border-[var(--border-default)] bg-[var(--bg-overlay)] px-4 py-2.5 text-[14px] font-semibold text-[var(--text-100)] transition-colors hover:bg-[rgba(var(--bg-overlay-rgb),0.8)] disabled:opacity-50";

// There is no "What brings you to TRIMS?" step: nothing would store or read the
// answer.
type StepId = 1 | 2 | 3;

const STEPS: { id: StepId; title: string; caption: string }[] = [
  { id: 1, title: "Workspace", caption: "Your links, team and analytics live here" },
  { id: 2, title: "Teammates", caption: "Optional: invite anytime" },
  { id: 3, title: "First link", caption: "See the whole thing work" },
];

const EMAIL_RE = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

// Server rule for workspace names (POST/PATCH /api/workspaces): 3–50 characters.
const NAME_MIN = 3;
const NAME_MAX = 50;

// 30 chars, not 48: POST /api/workspaces validates against ^[a-z0-9-]{3,30}$
// while /check-slug allows up to 50, so a longer slug reports "available" and
// then fails creation with "Invalid workspace slug".
const SLUG_MAX = 30;

function slugify(value: string) {
  return value
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+/, "")
    .slice(0, SLUG_MAX)
    // Trim a trailing dash only after slicing, since the cut can create one and
    // the server rejects slugs that end in a dash.
    .replace(/-+$/, "");
}

// Left rail. A persistent branded column: progress you can read at a glance,
// plus a line of context per step, which fits narrow screens where a horizontal
// stepper would truncate.
function Rail({ current, onSkip, skipLabel }: { current: StepId; onSkip: () => void; skipLabel: string | null }) {
  return (
    <aside
      className="relative hidden shrink-0 flex-col justify-between overflow-hidden border-r p-10 lg:flex lg:w-[380px]"
      style={{ background: PANEL, borderColor: LINE }}
    >
      {/* The two blurred "ambient wash" orbs that sat here are gone, for the same
          reason the 2FA screen lost its glow: decoration that reads as generated,
          and the coral one was the only warm colour left on a monochrome screen. */}
      <div className="relative">
        <div className="flex items-center gap-2.5">
          <LogoMark size={26} decorative />
          <span className="text-[13px] font-bold tracking-[0.16em]" style={{ color: TEXT }}>TRIMS</span>
        </div>

        <h2 className="mt-10 text-[30px] leading-[1.1]" style={{ ...serif, fontWeight: 700, color: TEXT, letterSpacing: "-0.02em" }}>
          Let&apos;s get your
          <br />
          workspace ready.
        </h2>
        <p className="mt-3 max-w-[280px] text-[14px] leading-relaxed" style={{ color: MUTED }}>
          Three short steps. You can skip anything and come back to it later.
        </p>

        <ol className="mt-10 space-y-1">
          {STEPS.map((s) => {
            const done = current > s.id;
            const active = current === s.id;
            return (
              <li key={s.id} className="relative flex gap-4 pb-6 last:pb-0">
                {/* Connector */}
                {s.id !== STEPS.length && (
                  <span
                    aria-hidden
                    className="absolute left-[13px] top-[26px] bottom-0 w-px transition-colors"
                    style={{ background: done ? BRAND : LINE }}
                  />
                )}
                <span
                  className="relative z-10 flex h-[27px] w-[27px] shrink-0 items-center justify-center rounded-full border text-[12px] font-semibold transition-all"
                  style={
                    // The tick uses the brand-contrast colour: the brand is ink,
                    // so a fixed "#fff" on a near-white brand would make it
                    // disappear.
                    done
                      ? { background: BRAND, borderColor: BRAND, color: "var(--brand-ink)" }
                      : active
                        ? { background: BRAND_TINT, borderColor: BRAND, color: BRAND }
                        : { background: FIELD, borderColor: LINE, color: FAINT }
                  }
                >
                  {done ? <IconCheck className="h-3.5 w-3.5" /> : s.id}
                </span>
                <div className="pt-0.5">
                  <p className="text-[14px] font-semibold transition-colors" style={{ color: active || done ? TEXT : FAINT }}>
                    {s.title}
                  </p>
                  <p className="mt-0.5 text-[12.5px] leading-snug" style={{ color: active ? MUTED : FAINT }}>
                    {s.caption}
                  </p>
                </div>
              </li>
            );
          })}
        </ol>
      </div>

      {skipLabel && (
        <button type="button" onClick={onSkip} className="relative self-start text-[13px] transition-colors hover:underline" style={{ color: FAINT }}>
          {skipLabel}
        </button>
      )}
    </aside>
  );
}

// Compact progress for narrow screens, where the rail is hidden.
function MobileProgress({ current, onSkip, skipLabel }: { current: StepId; onSkip: () => void; skipLabel: string | null }) {
  const pct = (current / STEPS.length) * 100;
  return (
    <div className="border-b px-5 py-4 lg:hidden" style={{ borderColor: LINE, background: PANEL }}>
      <div className="flex items-center justify-between">
        <div className="flex items-center gap-2">
          <LogoMark size={22} decorative />
          <span className="text-[12px] font-bold tracking-[0.16em]" style={{ color: TEXT }}>TRIMS</span>
        </div>
        {skipLabel && <button type="button" onClick={onSkip} className="text-[12.5px]" style={{ color: FAINT }}>{skipLabel}</button>}
      </div>
      <div className="mt-3 flex items-center gap-3">
        <div className="h-1 flex-1 overflow-hidden rounded-full" style={{ background: LINE }}>
          <motion.div className="h-full rounded-full" style={{ background: BRAND }} initial={{ width: 0 }} animate={{ width: `${pct}%` }} transition={{ duration: 0.35, ease: [0.16, 1, 0.3, 1] }} />
        </div>
        <span className="text-[12px] tabular-nums" style={{ color: FAINT }}>{current}/{STEPS.length}</span>
      </div>
      <p className="mt-2 text-[13px] font-semibold" style={{ color: TEXT }}>{STEPS[current - 1].title}</p>
    </div>
  );
}

function StepHeading({ title, sub }: { title: string; sub: string }) {
  return (
    <div className="space-y-2">
      <h1 className="text-[28px] leading-[1.12]" style={{ ...serif, fontWeight: 700, color: TEXT, letterSpacing: "-0.02em" }}>{title}</h1>
      <p className="text-[14.5px] leading-relaxed" style={{ color: MUTED }}>{sub}</p>
    </div>
  );
}

export default function OnboardingPage() {
  const router = useRouter();
  const { setActiveWorkspace } = useAppStore();
  const { user, loading: authLoading } = useAuth();

  // Gate: must verify email before onboarding.
  useEffect(() => {
    if (!authLoading && user && !user.emailVerified) {
      router.replace("/verify-email/pending");
    }
  }, [authLoading, user, router]);

  // An invitee who signed up (or used Google) from an invite link joins that
  // workspace instead of creating their own, so skip setup and go back to it.
  const [pendingInvite] = useState<string | null>(() => {
    const p = getPendingNext();
    return isInvitePath(p) ? p : null;
  });
  useEffect(() => {
    if (pendingInvite && !authLoading && user?.emailVerified) router.replace(pendingInvite);
  }, [pendingInvite, authLoading, user, router]);

  // Read after mount: localStorage does not exist on the server.
  const [continueToBilling, setContinueToBilling] = useState(false);
  useEffect(() => {
    setContinueToBilling((getPendingNext() ?? "").split(/[?#]/)[0] === "/billing");
  }, []);

  const [step, setStep] = useState<StepId>(1);
  const [busy, setBusy] = useState(false);
  const [done, setDone] = useState(false);

  const [workspaceId, setWorkspaceId] = useState<string | null>(null);
  // Name/slug as last saved on the server. Set for a pre-existing workspace and
  // after step 1 creates one, so Back -> Continue renames instead of creating a
  // second workspace.
  const [savedWs, setSavedWs] = useState<{ name: string; slug: string } | null>(null);
  const [workspaceName, setWorkspaceName] = useState("");
  const [slug, setSlug] = useState("");
  const [slugEdited, setSlugEdited] = useState(false);
  const [logoFile, setLogoFile] = useState<File | null>(null);
  const [logoPreview, setLogoPreview] = useState<string | null>(null);
  // Set when the workspace already existed (older accounts, or one created
  // through the API), so step 2 renames instead of creating a duplicate.
  const [preexisting, setPreexisting] = useState(false);
  // The file last uploaded, so Back -> Continue does not upload it again.
  const uploadedLogo = useRef<File | null>(null);

  const [invites, setInvites] = useState<string[]>([""]);
  const [linkUrl, setLinkUrl] = useState("");
  const [createdLink, setCreatedLink] = useState<CreateLinkResponse | null>(null);

  // Detect an existing workspace. Google sign-ups and new email sign-ups have
  // none, so step 2 creates one; anyone who already has one edits it in place.
  const { data: existing, isLoading: loadingWorkspaces } = useQuery({
    queryKey: ["onboarding", "workspaces"],
    queryFn: () => api.workspaces.list(),
    staleTime: 0,
  });

  useEffect(() => {
    if (!existing || existing.length === 0) return;
    const ws = existing[0];
    setWorkspaceId(ws.id);
    setSavedWs((s) => s ?? { name: ws.name || "", slug: ws.slug || "" });
    setPreexisting(true);
    setWorkspaceName((n) => n || ws.name || "");
    setSlug((s) => s || ws.slug || "");
    setActiveWorkspace(ws);
  }, [existing, setActiveWorkspace]);

  // Seed the workspace name from the person's name so the field is rarely empty.
  useEffect(() => {
    if (preexisting || !user?.name) return;
    setWorkspaceName((n) => n || `${user.name.split(" ")[0]}'s workspace`);
  }, [user?.name, preexisting]);

  useEffect(() => {
    if (!slugEdited) setSlug(slugify(workspaceName));
  }, [workspaceName, slugEdited]);

  // Debounced availability check, skipped when the slug is already ours.
  const [debouncedSlug, setDebouncedSlug] = useState("");
  useEffect(() => {
    const t = setTimeout(() => setDebouncedSlug(slug), 450);
    return () => clearTimeout(t);
  }, [slug]);

  const ownSlug = !!savedWs && savedWs.slug === debouncedSlug;
  const { data: slugCheck, isFetching: checkingSlug } = useQuery({
    queryKey: ["onboarding", "slug", debouncedSlug],
    queryFn: () => api.workspaces.checkSlug(debouncedSlug),
    enabled: debouncedSlug.length >= 3 && !ownSlug,
  });
  const slugTaken = !ownSlug && slugCheck?.available === false;
  const slugFree = ownSlug || (slugCheck?.available === true && slug.length >= 3);

  useEffect(() => {
    if (!logoFile) { setLogoPreview(null); return; }
    const url = URL.createObjectURL(logoFile);
    setLogoPreview(url);
    return () => URL.revokeObjectURL(url);
  }, [logoFile]);

  const validInvites = useMemo(
    () => invites.map((e) => e.trim()).filter((e) => EMAIL_RE.test(e)),
    [invites],
  );

  const nameLen = workspaceName.trim().length;
  const nameValid = nameLen >= NAME_MIN && nameLen <= NAME_MAX;

  const canAdvance = () => {
    switch (step) {
      case 1: return nameValid && slug.length >= 3 && !slugTaken && !checkingSlug;
      default: return true;
    }
  };

  // Team invites are a paid feature (server: FeatureTeamMembers). Free plans see
  // the step as a Pro feature with upgrade/skip, instead of a call that 403s.
  const teamAccess = useFeatureAccess("team_members");
  const invitesLocked = teamAccess === "denied";
  const openUpgrade = useUpgrade();

  // Step 1: create or rename, then upload any staged logo
  const saveWorkspace = async () => {
    let id = workspaceId;
    const trimmed = workspaceName.trim();
    if (id && savedWs) {
      // Already exists (pre-existing, or created earlier in this flow).
      if (savedWs.name !== trimmed || savedWs.slug !== slug) {
        await api.workspaces.update(id, { name: trimmed, slug });
        setSavedWs({ name: trimmed, slug });
      }
    } else {
      const ws = await api.workspaces.create({ name: trimmed, slug });
      id = ws.id;
      setWorkspaceId(ws.id);
      setSavedWs({ name: ws.name || trimmed, slug: ws.slug || slug });
      setActiveWorkspace(ws);
    }

    // The logo is staged during step 2 and uploaded once a workspace exists,
    // because an upload needs a workspace id.
    if (logoFile && id && uploadedLogo.current !== logoFile) {
      try {
        await api.workspaces.uploadImage(id, logoFile, "logo");
        uploadedLogo.current = logoFile;
      } catch {
        toast.error("Workspace saved, but the logo upload failed");
      }
    }
    return id;
  };

  const inviteMutation = useMutation({
    mutationFn: (wsId: string) => api.team.invite({ emails: validInvites, role: "editor", workspaceId: wsId }),
  });

  const linkMutation = useMutation({
    mutationFn: (wsId: string) => api.links.create({ url: withScheme(linkUrl), workspaceId: wsId }),
  });

  const advance = async () => {
    if (!canAdvance() || busy) return;
    setBusy(true);
    try {
      if (step === 1) {
        await saveWorkspace();
        setStep(2);
      } else if (step === 2) {
        if (!invitesLocked && validInvites.length > 0 && workspaceId) {
          try {
            const results = await inviteMutation.mutateAsync(workspaceId);
            const unsent = results.filter((r) => !r.emailSent);
            if (unsent.length === 0) {
              toast.success(`Invited ${results.length} teammate${results.length === 1 ? "" : "s"}`);
            } else {
              toast.warning(
                `Invite created, but we couldn't email ${unsent.map((r) => r.email).join(", ")}. Resend it from the Team page to get a link you can share.`,
              );
            }
            setInvites([""]);
          } catch (e) {
            // Never trap someone in onboarding over an optional step.
            const msg = e instanceof ApiError ? e.message : "Couldn't send the invites";
            toast.error(`${msg} You can invite people later from the Team page.`);
          }
        }
        setStep(3);
      } else if (step === 3) {
        if (linkUrl.trim() && workspaceId) {
          try {
            const link = await linkMutation.mutateAsync(workspaceId);
            setCreatedLink(link);
          } catch (e) {
            toast.error(e instanceof ApiError ? e.message : "Couldn't create that link");
            setBusy(false);
            return;
          }
        }
        setDone(true);
      }
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Something went wrong");
    } finally {
      setBusy(false);
    }
  };

  const back = () => { if (step > 1) setStep((s) => (s - 1) as StepId); };

  // /dashboard, not /{slug}: there is no workspace-slug route in the app, and
  // src/middleware.ts claims every non-reserved single-segment path as a short code,
  // so sending someone to /{slug} would try to resolve their workspace name as a
  // short link.
  // A page the visitor picked before signing up (e.g. /billing from the pricing
  // page) wins over the dashboard.
  const finish = useCallback(() => {
    const pending = getPendingNext();
    clearPendingNext();
    router.push(pending || "/dashboard");
  }, [router]);

  // Enter advances, except inside the multi-line invite list.
  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === "Enter" && !e.shiftKey && step !== 2) {
      e.preventDefault();
      void advance();
    }
  };

  const skipAll = () => router.push("/dashboard");
  const skipLabel = "Skip setup for now";

  if (authLoading || loadingWorkspaces || (pendingInvite && user?.emailVerified)) {
    return (
      <div role="status" className="flex min-h-screen items-center justify-center" style={{ background: INK }}>
        <IconLoader2 className="h-5 w-5 animate-spin" style={{ color: FAINT }} aria-hidden />
        <span className="sr-only">Loading your workspace…</span>
      </div>
    );
  }

  return (
    <div className="flex min-h-screen" style={{ background: INK }}>
      <Rail current={step} onSkip={skipAll} skipLabel={skipLabel} />

      <div className="flex min-w-0 flex-1 flex-col">
        <MobileProgress current={step} onSkip={skipAll} skipLabel={skipLabel} />

        <main className="flex flex-1 items-center justify-center px-5 py-10 sm:px-10">
          <div className="w-full max-w-[520px]" onKeyDown={onKeyDown}>
            <AnimatePresence mode="wait" initial={false}>
              {done ? (
                <DoneCard key="done" link={createdLink} onFinish={finish} finishLabel={continueToBilling ? "Continue to billing" : "Go to dashboard"} />
              ) : (
                <motion.div
                  key={step}
                  initial={{ opacity: 0, y: 12 }}
                  animate={{ opacity: 1, y: 0 }}
                  exit={{ opacity: 0, y: -8 }}
                  transition={{ duration: 0.22, ease: [0.16, 1, 0.3, 1] }}
                  className="space-y-7"
                >
                  {step === 1 && (
                    <>
                      <StepHeading
                        title={preexisting ? "Confirm your workspace" : "Name your workspace"}
                        sub={preexisting
                          ? "You already have one: adjust it here if you'd like."
                          : "A workspace holds your links, analytics and teammates."}
                      />

                      <div className="space-y-5">
                        <div className="space-y-1.5">
                          <label htmlFor="ws-name" className={LABEL}>Workspace name</label>
                          <input
                            id="ws-name" className={INPUT} value={workspaceName} autoFocus disabled={busy}
                            placeholder="Acme Inc." maxLength={NAME_MAX}
                            aria-invalid={nameLen > 0 && !nameValid}
                            onChange={(e) => setWorkspaceName(e.target.value)}
                          />
                          <p className={cn(HINT, nameLen > 0 && nameLen < NAME_MIN && "text-[#FF8A6B]")}>
                            {nameLen > 0 && nameLen < NAME_MIN
                              ? `Use at least ${NAME_MIN} characters.`
                              : "This is how teammates will see it."}
                          </p>
                        </div>

                        <div className="space-y-1.5">
                          <label htmlFor="ws-slug" className={LABEL}>Workspace ID</label>
                          <div
                            className={cn("flex items-center overflow-hidden rounded-xl border transition-all focus-within:ring-2", busy && "opacity-50")}
                            style={{
                              borderColor: slugTaken ? "var(--danger)" : LINE,
                              background: FIELD,
                              // @ts-expect-error CSS custom property for the focus ring tint
                              "--tw-ring-color": slugTaken ? "rgba(var(--danger-rgb),0.15)" : "var(--brand-subtle)",
                            }}
                          >
                            <input
                              id="ws-slug" value={slug} disabled={busy} placeholder="acme" maxLength={SLUG_MAX}
                              onChange={(e) => { setSlugEdited(true); setSlug(slugify(e.target.value)); }}
                              className="min-w-0 flex-1 bg-transparent py-3 pl-3.5 pr-2 font-mono text-[15px] outline-none"
                              style={{ color: TEXT }}
                            />
                            <span className="flex w-9 shrink-0 items-center justify-center" aria-hidden>
                              {checkingSlug && <IconLoader2 className="h-4 w-4 animate-spin" style={{ color: FAINT }} />}
                              {!checkingSlug && slugTaken && <IconX className="h-4 w-4" style={{ color: "var(--danger)" }} />}
                              {!checkingSlug && slugFree && <IconCheck className="h-4 w-4" style={{ color: "var(--success)" }} />}
                            </span>
                          </div>
                          <p className={cn(HINT, slugTaken && "text-[#FF8A6B]")}>
                            {slugTaken
                              ? "That ID is taken: try another."
                              : "An internal identifier for this workspace, not a web address. Lowercase letters, numbers and dashes."}
                          </p>
                        </div>

                        <div className="space-y-1.5">
                          <label htmlFor="ws-logo" className={LABEL}>Logo <span style={{ color: FAINT }}>(optional)</span></label>
                          {/* The file input was display:none, so the picker could not be
                              reached from the keyboard. It is visually hidden instead, and
                              the box shows the focus ring. */}
                          <label
                            className="flex cursor-pointer items-center gap-4 rounded-xl border border-dashed p-3.5 transition-colors hover:bg-[rgba(var(--wash-rgb),0.02)] focus-within:ring-2 focus-within:ring-[rgba(var(--brand-rgb),0.3)]"
                            style={{ borderColor: LINE }}
                          >
                            <span className="flex h-12 w-12 shrink-0 items-center justify-center overflow-hidden rounded-xl" style={{ background: FIELD }}>
                              {logoPreview
                                // eslint-disable-next-line @next/next/no-img-element
                                ? <img src={logoPreview} alt="" className="h-full w-full object-cover" />
                                : <IconUpload className="h-5 w-5" style={{ color: FAINT }} />}
                            </span>
                            <span className="min-w-0 flex-1">
                              <span className="block truncate text-[13.5px] font-medium" style={{ color: TEXT }}>
                                {logoFile ? logoFile.name : "Upload a logo"}
                              </span>
                              <span className="block text-[12px]" style={{ color: FAINT }}>PNG, JPG or SVG · up to 2 MB</span>
                            </span>
                            {logoFile && (
                              <button
                                type="button"
                                onClick={(e) => { e.preventDefault(); setLogoFile(null); }}
                                className="shrink-0 rounded-lg p-2 transition-colors hover:bg-[rgba(var(--wash-rgb),0.06)]"
                                aria-label="Remove logo"
                              >
                                <IconTrash className="h-4 w-4" style={{ color: FAINT }} />
                              </button>
                            )}
                            <input
                              id="ws-logo" type="file" accept="image/*" className="sr-only" disabled={busy}
                              onChange={(e) => {
                                const f = e.target.files?.[0];
                                e.target.value = "";
                                if (!f) return;
                                if (f.size > 2 * 1024 * 1024) { toast.error("Logo must be 2 MB or smaller"); return; }
                                setLogoFile(f);
                              }}
                            />
                          </label>
                        </div>
                      </div>
                    </>
                  )}

                  {step === 2 && invitesLocked && (
                    <>
                      <StepHeading title="Bring your team in" sub="Inviting teammates is part of the Pro plan. Skip this for now, or upgrade and invite people right away." />
                      <div className="rounded-2xl border p-5" style={{ borderColor: LINE, background: FIELD }}>
                        <div className="flex items-start gap-3">
                          <span className="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl" style={{ background: BRAND_TINT, color: BRAND }}>
                            <IconLock className="h-[18px] w-[18px]" />
                          </span>
                          <div className="min-w-0">
                            <p className="text-[14.5px] font-semibold" style={{ color: TEXT }}>Team invites are a Pro feature</p>
                            <p className="mt-1 text-[13px] leading-relaxed" style={{ color: MUTED }}>
                              Your workspace is on the Free plan. You can upgrade any time and invite people from the Team page.
                            </p>
                          </div>
                        </div>
                        <div className="mt-4 flex flex-wrap gap-2">
                          <button
                            type="button"
                            className={BTN_OUTLINE}
                            onClick={() => openUpgrade({ feature: "team_members", message: "Invite teammates to your workspace with the Pro plan." })}
                          >
                            See upgrade options
                          </button>
                          <button type="button" className={BTN_GHOST} onClick={() => setStep(3)}>
                            Skip for now
                          </button>
                        </div>
                      </div>
                    </>
                  )}

                  {step === 2 && !invitesLocked && (
                    <>
                      <StepHeading title="Bring your team in" sub="They'll get an email invite. Skip this and add people whenever." />
                      <div className="space-y-3">
                        {invites.map((email, i) => {
                          const invalid = email.trim().length > 0 && !EMAIL_RE.test(email.trim());
                          return (
                            <div key={i} className="space-y-1.5">
                              <div className="flex items-center gap-2">
                                <div className="relative flex-1">
                                  <IconUsers className="pointer-events-none absolute left-3.5 top-1/2 h-4 w-4 -translate-y-1/2" style={{ color: FAINT }} aria-hidden />
                                  <input
                                    type="email" value={email} placeholder="teammate@company.com" disabled={busy}
                                    aria-label={`Teammate ${i + 1} email`}
                                    aria-invalid={invalid}
                                    aria-describedby={invalid ? `invite-${i}-error` : undefined}
                                    onChange={(e) => setInvites(invites.map((v, idx) => (idx === i ? e.target.value : v)))}
                                    className={cn(INPUT, "pl-10")}
                                    style={invalid ? { borderColor: "var(--danger)" } : undefined}
                                  />
                                </div>
                                {invites.length > 1 && (
                                  <button type="button" onClick={() => setInvites(invites.filter((_, idx) => idx !== i))}
                                    className="rounded-xl p-2.5 transition-colors hover:bg-[rgba(var(--wash-rgb),0.06)]" aria-label={`Remove teammate ${i + 1}`}>
                                    <IconX className="h-4 w-4" style={{ color: FAINT }} aria-hidden />
                                  </button>
                                )}
                              </div>
                              {/* A red border alone said nothing, and the address was then
                                  silently left out of the invites that were sent. */}
                              {invalid && (
                                <p id={`invite-${i}-error`} className="text-[12px] font-medium text-[var(--danger)]">
                                  Check this address. It won&apos;t be invited as typed.
                                </p>
                              )}
                            </div>
                          );
                        })}
                        {invites.length < 5 && (
                          <button type="button" onClick={() => setInvites([...invites, ""])} className={cn(BTN_OUTLINE, "w-full")}>
                            <IconPlus className="h-4 w-4" /> Add another
                          </button>
                        )}
                        <p className={HINT}>
                          {validInvites.length > 0
                            ? `${validInvites.length} invite${validInvites.length === 1 ? "" : "s"} ready to send.`
                            : "Up to 5 now: more from the Team page later."}
                        </p>
                      </div>
                    </>
                  )}

                  {step === 3 && (
                    <>
                      <StepHeading title="Shorten your first link" sub="Paste any URL. You'll get a short link and live analytics from the first click." />
                      <div className="space-y-4">
                        <div className="space-y-1.5">
                          <label htmlFor="first-link" className={LABEL}>Destination URL</label>
                          <div className="relative">
                            <IconLink className="pointer-events-none absolute left-3.5 top-1/2 h-4 w-4 -translate-y-1/2" style={{ color: FAINT }} />
                            <input
                              id="first-link" value={linkUrl} disabled={busy} autoFocus
                              inputMode="url" autoCapitalize="none" autoCorrect="off" spellCheck={false}
                              placeholder="https://example.com/spring-campaign"
                              onChange={(e) => setLinkUrl(e.target.value)}
                              className={cn(INPUT, "pl-10")}
                            />
                          </div>
                          <p className={HINT}>Leave it blank to finish without creating a link.</p>
                        </div>

                        <AnimatePresence>
                          {linkUrl.trim() && (
                            <motion.div
                              initial={{ opacity: 0, y: 8 }} animate={{ opacity: 1, y: 0 }} exit={{ opacity: 0, y: 8 }}
                              className="rounded-xl border p-4"
                              style={{ borderColor: "var(--brand-border)", background: BRAND_TINT }}
                            >
                              <div className="flex items-center gap-2">
                                <IconSparkles className="h-3.5 w-3.5" style={{ color: BRAND }} />
                                <span className="text-[12px] font-semibold uppercase tracking-wider" style={{ color: BRAND }}>Preview</span>
                              </div>
                              <p className="mt-2 font-mono text-[14px]" style={{ color: TEXT }}>
                                trims.app/<span style={{ color: FAINT }}>••••••</span>
                              </p>
                              <p className="mt-1 truncate text-[12px]" style={{ color: FAINT }}>→ {withScheme(linkUrl)}</p>
                            </motion.div>
                          )}
                        </AnimatePresence>
                      </div>
                    </>
                  )}
                </motion.div>
              )}
            </AnimatePresence>
          </div>
        </main>

        {!done && (
          <footer className="border-t px-5 py-4 sm:px-10" style={{ borderColor: LINE }}>
            <div className="mx-auto flex max-w-[520px] items-center justify-between gap-3">
              <button type="button" onClick={back} disabled={step === 1 || busy} className={BTN_GHOST}>
                <IconArrowLeft className="h-4 w-4" /> Back
              </button>
              <div className="flex items-center gap-1">
                {step >= 2 && (
                  <button type="button" onClick={() => (step === 3 ? setDone(true) : setStep(3))} disabled={busy} className={BTN_GHOST}>
                    Skip
                  </button>
                )}
                <button type="button" onClick={advance} disabled={!canAdvance() || busy} className={BTN_PRIMARY}>
                  {busy && <IconLoader2 className="h-4 w-4 animate-spin" />}
                  {step === 3 ? "Finish" : "Continue"}
                  {!busy && <IconArrowRight className="h-4 w-4" />}
                </button>
              </div>
            </div>
          </footer>
        )}
      </div>
    </div>
  );
}

// Success
// Ending on a result rather than a silent redirect: the first link is right
// there, copyable, which is the moment the product proves itself.
function DoneCard({ link, onFinish, finishLabel }: { link: CreateLinkResponse | null; onFinish: () => void; finishLabel: string }) {
  const [copied, setCopied] = useState(false);
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => () => { if (timer.current) clearTimeout(timer.current); }, []);

  const copy = () => {
    if (!link) return;
    navigator.clipboard.writeText(link.shortUrl)
      .then(() => {
        setCopied(true);
        if (timer.current) clearTimeout(timer.current);
        timer.current = setTimeout(() => setCopied(false), 1800);
      })
      .catch(() => toast.error("Couldn't copy to clipboard"));
  };

  return (
    <motion.div
      key="done"
      initial={{ opacity: 0, scale: 0.97 }}
      animate={{ opacity: 1, scale: 1 }}
      transition={{ duration: 0.3, ease: [0.16, 1, 0.3, 1] }}
      className="space-y-7 text-center"
    >
      <motion.span
        initial={{ scale: 0.5, opacity: 0 }}
        animate={{ scale: 1, opacity: 1 }}
        transition={{ delay: 0.08, type: "spring", stiffness: 220, damping: 16 }}
        className="mx-auto flex h-16 w-16 items-center justify-center rounded-2xl"
        style={{ background: "var(--success-subtle)", boxShadow: "0 0 0 4px var(--success-subtle)" }}
      >
        <IconCheck className="h-8 w-8" style={{ color: "var(--success)" }} aria-hidden />
      </motion.span>

      <div className="space-y-2">
        <h1 className="text-[28px] leading-tight" style={{ ...serif, fontWeight: 700, color: TEXT, letterSpacing: "-0.02em" }}>
          You&apos;re all set.
        </h1>
        <p className="text-[14.5px]" style={{ color: MUTED }}>
          {link ? "Your first link is live: share it and watch the analytics fill in." : "Your workspace is ready when you are."}
        </p>
      </div>

      {link && (
        <div className="rounded-2xl border p-4 text-left" style={{ borderColor: LINE, background: FIELD }}>
          <p className="text-[12px] font-semibold uppercase tracking-wider" style={{ color: FAINT }}>Your short link</p>
          <div className="mt-2 flex items-center gap-2">
            <code className="min-w-0 flex-1 truncate font-mono text-[15px]" style={{ color: TEXT }}>{link.shortUrl}</code>
            <button type="button" onClick={copy} className="shrink-0 rounded-lg p-2 transition-colors hover:bg-[rgba(var(--wash-rgb),0.06)]" aria-label="Copy short link">
              {copied ? <IconCheck className="h-4 w-4" style={{ color: "var(--success)" }} aria-hidden /> : <IconCopy className="h-4 w-4" style={{ color: MUTED }} aria-hidden />}
            </button>
            <span className="sr-only" role="status">{copied ? "Short link copied." : ""}</span>
            <a href={link.shortUrl} target="_blank" rel="noopener noreferrer" className="shrink-0 rounded-lg p-2 transition-colors hover:bg-[rgba(var(--wash-rgb),0.06)]" aria-label="Open short link">
              <IconExternalLink className="h-4 w-4" style={{ color: MUTED }} />
            </a>
          </div>
        </div>
      )}

      <button type="button" onClick={onFinish} className={cn(BTN_PRIMARY, "w-full")}>
        {finishLabel} <IconArrowRight className="h-4 w-4" aria-hidden />
      </button>
    </motion.div>
  );
}
