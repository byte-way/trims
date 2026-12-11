"use client";

/**
 * Help Centre.
 *
 * The place in the product to answer a question, opened from the sidebar's Help
 * entry.
 *
 * Two decisions shape the layout:
 *
 *  - Search is the primary control, not the category list. People arrive here
 *    with a symptom or a pasted error message, not with a topic in mind, so the
 *    field is focused-first, matches article text as well as titles, and shows a
 *    live count. Categories are the fallback for browsing.
 *
 *  - Answers are collapsed by default and expand in place, with the URL hash
 *    tracking the open one so a link to a specific answer can be shared. A
 *    matching search expands everything, because when three results are left,
 *    hiding their content behind another click is just friction.
 */

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import Link from "next/link";
import {
  IconSearch, IconX, IconChevronRight, IconExternalLink, IconAlertTriangle,
  IconInfoCircle, IconMail, IconBook, IconLifebuoy, IconArrowRight,
  IconRocket, IconLink as IconLinkIcon, IconQrcode, IconWorld, IconChartBar,
  IconCreditCard, IconUsers, IconApi, IconShieldLock, IconTool,
} from "@tabler/icons-react";
import { Input } from "@/components/ui/input";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import {
  HELP_ARTICLES, HELP_CATEGORIES, searchHelp,
  type HelpArticle, type HelpBlock, type HelpCategoryId,
} from "@/lib/help-content";

const CATEGORY_ICONS: Record<HelpCategoryId, typeof IconRocket> = {
  start: IconRocket,
  links: IconLinkIcon,
  qr: IconQrcode,
  domains: IconWorld,
  analytics: IconChartBar,
  plans: IconCreditCard,
  team: IconUsers,
  developers: IconApi,
  account: IconShieldLock,
  fixes: IconTool,
};

/** Straight to the answers people ask for most, by name rather than by category. */
const POPULAR: { id: string; label: string }[] = [
  { id: "domain-add", label: "Use my own domain" },
  { id: "fix-alias-taken", label: "Alias already taken" },
  { id: "plans-limits", label: "All plan limits" },
  { id: "analytics-delay", label: "Clicks not showing" },
  { id: "account-2fa-locked-out", label: "Lost my 2FA device" },
  { id: "fix-still-free", label: "Paid but still Free" },
  { id: "bulk-create", label: "Create links in bulk" },
  { id: "api-start", label: "First API call" },
];

function Block({ block }: { block: HelpBlock }) {
  switch (block.kind) {
    case "p":
      return <p className="text-[13px] leading-relaxed text-[var(--text-200)]">{block.text}</p>;
    case "steps":
      return (
        <ol className="space-y-2">
          {block.items.map((item, i) => (
            <li key={i} className="flex gap-2.5 text-[13px] leading-relaxed text-[var(--text-200)]">
              <span className="mt-0.5 flex h-[18px] w-[18px] shrink-0 items-center justify-center rounded-full bg-[var(--bg-overlay)] text-[11px] font-semibold text-[var(--text-300)]">
                {i + 1}
              </span>
              <span>{item}</span>
            </li>
          ))}
        </ol>
      );
    case "bullets":
      return (
        <ul className="space-y-1.5">
          {block.items.map((item, i) => (
            <li key={i} className="flex gap-2.5 text-[13px] leading-relaxed text-[var(--text-200)]">
              <span className="mt-[7px] h-1 w-1 shrink-0 rounded-full bg-[var(--text-400)]" />
              <span>{item}</span>
            </li>
          ))}
        </ul>
      );
    case "note":
      return (
        <div className="flex gap-2.5 rounded-[var(--r-md)] border border-[var(--border-subtle)] bg-[var(--bg-overlay)] p-3">
          <IconInfoCircle className="mt-[1px] h-4 w-4 shrink-0 text-[var(--text-300)]" />
          <p className="text-[12.5px] leading-relaxed text-[var(--text-200)]">{block.text}</p>
        </div>
      );
    case "warn":
      return (
        <div className="flex gap-2.5 rounded-[var(--r-md)] border border-[rgba(245,158,11,0.32)] bg-[rgba(245,158,11,0.07)] p-3">
          <IconAlertTriangle className="mt-[1px] h-4 w-4 shrink-0 text-[var(--warning)]" />
          <p className="text-[12.5px] leading-relaxed text-[var(--text-200)]">{block.text}</p>
        </div>
      );
    case "code":
      return (
        <div className="overflow-hidden rounded-[var(--r-md)] border border-[var(--border-subtle)] bg-[var(--bg-overlay)]">
          {block.label && (
            <div className="border-b border-[var(--border-subtle)] px-3 py-1.5 text-[12px] font-medium text-[var(--text-300)]">
              {block.label}
            </div>
          )}
          <pre className="overflow-x-auto p-3 text-[12px] leading-relaxed text-[var(--text-100)] scrollbar-thin">
            <code>{block.text}</code>
          </pre>
        </div>
      );
    case "fields":
      return (
        <div className="divide-y divide-[var(--border-subtle)] overflow-hidden rounded-[var(--r-md)] border border-[var(--border-subtle)]">
          {block.rows.map((row, i) => (
            <div key={i} className="grid gap-1 p-2.5 sm:grid-cols-[minmax(140px,34%)_1fr] sm:gap-3">
              <div className="text-[12px] font-medium text-[var(--text-100)]">{row.name}</div>
              <div className="text-[12.5px] leading-relaxed text-[var(--text-200)]">{row.value}</div>
            </div>
          ))}
        </div>
      );
    case "link":
      return (
        <Link
          href={block.href}
          className="inline-flex items-center gap-1.5 text-[12.5px] font-medium text-[var(--brand)] hover:underline"
        >
          {block.label}
          <IconArrowRight className="h-3.5 w-3.5" />
        </Link>
      );
  }
}

function ArticleRow({
  article,
  open,
  onToggle,
}: {
  article: HelpArticle;
  open: boolean;
  onToggle: () => void;
}) {
  return (
    <div
      id={article.id}
      className={cn(
        "scroll-mt-24 rounded-[var(--r-md)] border transition-colors",
        open
          ? "border-[var(--border-default)] bg-[var(--bg-elevated)]"
          : "border-[var(--border-subtle)] hover:border-[var(--border-default)]",
      )}
    >
      <button
        type="button"
        onClick={onToggle}
        aria-expanded={open}
        aria-controls={`${article.id}-body`}
        className="flex w-full items-center gap-3 px-3.5 py-3 text-left"
      >
        <IconChevronRight
          className={cn(
            "h-4 w-4 shrink-0 text-[var(--text-400)] transition-transform",
            open && "rotate-90",
          )}
        />
        <span className="text-[13px] font-medium text-[var(--text-100)]">{article.title}</span>
      </button>
      {open && (
        <div id={`${article.id}-body`} className="space-y-3 border-t border-[var(--border-subtle)] px-3.5 py-3.5 pl-[42px]">
          {article.blocks.map((block, i) => (
            <Block key={i} block={block} />
          ))}
        </div>
      )}
    </div>
  );
}

export default function HelpPage() {
  const [query, setQuery] = useState("");
  const [category, setCategory] = useState<HelpCategoryId | "all">("all");
  const [openIds, setOpenIds] = useState<Set<string>>(new Set());
  const searchRef = useRef<HTMLInputElement>(null);

  // Deep link support: /help#domain-add opens that answer and scrolls to it.
  // Runs once: later hash changes come from clicking, which already sets state.
  useEffect(() => {
    const id = window.location.hash.replace("#", "");
    if (!id) return;
    if (!HELP_ARTICLES.some((a) => a.id === id)) return;
    setOpenIds(new Set([id]));
    // Defer so the row exists before we scroll to it.
    requestAnimationFrame(() => {
      document.getElementById(id)?.scrollIntoView({ block: "center" });
    });
  }, []);

  const searching = query.trim().length > 0;
  const hits = useMemo(() => searchHelp(query), [query]);

  const visible = useMemo(() => {
    const base = searching ? hits.map((h) => h.article) : HELP_ARTICLES;
    return category === "all" ? base : base.filter((a) => a.category === category);
  }, [hits, searching, category]);

  // Grouped for browsing; a search shows one flat, relevance-ordered list instead,
  // because splitting three results across nine headings hides them.
  const grouped = useMemo(() => {
    return HELP_CATEGORIES.map((cat) => ({
      category: cat,
      articles: visible.filter((a) => a.category === cat.id),
    })).filter((g) => g.articles.length > 0);
  }, [visible]);

  const toggle = useCallback((id: string) => {
    setOpenIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }, []);

  const openArticle = useCallback((id: string) => {
    setQuery("");
    setCategory("all");
    setOpenIds(new Set([id]));
    requestAnimationFrame(() => {
      document.getElementById(id)?.scrollIntoView({ block: "center", behavior: "smooth" });
    });
  }, []);

  // While searching, expand results: the answer is the point, and the result set
  // is already narrow.
  const isOpen = useCallback(
    (id: string) => (searching ? true : openIds.has(id)),
    [searching, openIds],
  );

  return (
    <div className="mx-auto max-w-[1100px] space-y-6">
      {/* Header + search */}
      <div className="space-y-4">
        <div className="flex items-start gap-3">
          <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-[var(--r-md)] border border-[var(--border-subtle)] bg-[var(--bg-overlay)]">
            <IconLifebuoy className="h-[18px] w-[18px] text-[var(--text-200)]" />
          </span>
          <div>
            <h1 className="text-[18px] font-semibold tracking-tight text-[var(--text-100)]">Help Centre</h1>
            <p className="mt-0.5 text-[13px] text-[var(--text-300)]">
              {HELP_ARTICLES.length} answers. Search by what you are trying to do, or paste the
              error message you saw.
            </p>
          </div>
          {/* Same entry point as /dashboard?tour=true, which clears the "seen"
              flag and starts the product tour on the dashboard. */}
          <Button asChild variant="outline" size="sm" className="ml-auto h-8 shrink-0 gap-1.5 text-xs">
            <Link href="/dashboard?tour=true">
              <IconArrowRight className="h-3.5 w-3.5" /> Replay product tour
            </Link>
          </Button>
        </div>

        <div className="relative">
          <IconSearch className="absolute left-3.5 top-1/2 h-4 w-4 -translate-y-1/2 text-[var(--text-400)]" />
          <Input
            ref={searchRef}
            autoFocus
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Search: custom domain, 2FA, alias taken, rate limit, refund…"
            aria-label="Search help"
            className="h-11 border-[var(--border-default)] bg-[var(--bg-elevated)] pl-10 pr-10 text-[13.5px] focus:border-[var(--brand)]"
          />
          {/* Results change as you type, with nothing announced. Always in the
              DOM so screen readers pick up the change. */}
          <span role="status" aria-live="polite" className="sr-only">
            {searching
              ? visible.length === 0
                ? "No answers match."
                : `${visible.length} ${visible.length === 1 ? "answer" : "answers"} found.`
              : ""}
          </span>
          {searching && (
            <button
              type="button"
              onClick={() => { setQuery(""); searchRef.current?.focus(); }}
              aria-label="Clear search"
              className="absolute right-3 top-1/2 -translate-y-1/2 rounded p-1 text-[var(--text-400)] hover:bg-[var(--bg-overlay)] hover:text-[var(--text-100)]"
            >
              <IconX className="h-4 w-4" />
            </button>
          )}
        </div>

        {/* Popular answers, only when idle, so they never compete with results. */}
        {!searching && (
          <div className="flex flex-wrap gap-1.5">
            {POPULAR.map((p) => (
              <button
                key={p.id}
                type="button"
                onClick={() => openArticle(p.id)}
                className="rounded-full border border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-3 py-1 text-[12px] text-[var(--text-200)] transition-colors hover:border-[var(--border-default)] hover:text-[var(--text-100)]"
              >
                {p.label}
              </button>
            ))}
          </div>
        )}
      </div>

      <div className="grid gap-6 lg:grid-cols-[210px_1fr]">
        {/* Category rail */}
        <nav aria-label="Help categories" className="lg:sticky lg:top-4 lg:self-start">
          <div className="flex gap-1.5 overflow-x-auto pb-1 scrollbar-thin lg:flex-col lg:overflow-visible lg:pb-0">
            <CategoryButton
              active={category === "all"}
              onClick={() => setCategory("all")}
              label="Everything"
              count={searching ? hits.length : HELP_ARTICLES.length}
              icon={IconBook}
            />
            {HELP_CATEGORIES.map((cat) => {
              const count = (searching ? hits.map((h) => h.article) : HELP_ARTICLES).filter(
                (a) => a.category === cat.id,
              ).length;
              return (
                <CategoryButton
                  key={cat.id}
                  active={category === cat.id}
                  onClick={() => setCategory(cat.id)}
                  label={cat.label}
                  count={count}
                  icon={CATEGORY_ICONS[cat.id]}
                  dim={searching && count === 0}
                />
              );
            })}
          </div>
        </nav>

        {/* Articles */}
        <div className="space-y-6">
          {searching && (
            <p className="text-[12px] text-[var(--text-300)]">
              {visible.length === 0
                ? "No matches"
                : `${visible.length} ${visible.length === 1 ? "answer" : "answers"} for "${query.trim()}"`}
            </p>
          )}

          {visible.length === 0 ? (
            <div className="rounded-[var(--r-md)] border border-[var(--border-subtle)] p-6 text-center">
              <p className="text-[13px] font-medium text-[var(--text-100)]">Nothing matched that</p>
              <p className="mx-auto mt-1 max-w-[420px] text-[12.5px] leading-relaxed text-[var(--text-300)]">
                Try fewer words, or a word from the error message itself. If it is not covered
                here, we would rather you asked than guessed.
              </p>
              <div className="mt-4 flex flex-wrap items-center justify-center gap-2">
                <Button asChild className="h-8 gap-1.5 text-[12px]">
                  <a href="mailto:info@trims.app">
                    <IconMail className="h-3.5 w-3.5" /> Email support
                  </a>
                </Button>
                <Button asChild variant="outline" className="h-8 gap-1.5 border-[var(--border-default)] text-[12px]">
                  <Link href="/contact">Contact form</Link>
                </Button>
              </div>
            </div>
          ) : searching ? (
            <div className="space-y-2">
              {visible.map((article) => (
                <ArticleRow
                  key={article.id}
                  article={article}
                  open={isOpen(article.id)}
                  onToggle={() => toggle(article.id)}
                />
              ))}
            </div>
          ) : (
            grouped.map((group) => {
              const Icon = CATEGORY_ICONS[group.category.id];
              return (
                <section key={group.category.id} aria-labelledby={`cat-${group.category.id}`}>
                  <div className="mb-2.5 flex items-center gap-2">
                    <Icon className="h-4 w-4 text-[var(--text-300)]" />
                    <h2 id={`cat-${group.category.id}`} className="text-[13px] font-semibold text-[var(--text-100)]">
                      {group.category.label}
                    </h2>
                    <span className="text-[12px] text-[var(--text-400)]">{group.category.blurb}</span>
                  </div>
                  <div className="space-y-2">
                    {group.articles.map((article) => (
                      <ArticleRow
                        key={article.id}
                        article={article}
                        open={isOpen(article.id)}
                        onToggle={() => toggle(article.id)}
                      />
                    ))}
                  </div>
                </section>
              );
            })
          )}

          {/* Still stuck */}
          <div className="rounded-[var(--r-md)] border border-[var(--border-subtle)] bg-[var(--bg-overlay)] p-4">
            <h2 className="text-[13px] font-semibold text-[var(--text-100)]">Still stuck?</h2>
            <p className="mt-1 text-[12.5px] leading-relaxed text-[var(--text-300)]">
              Email <span className="text-[var(--text-100)]">info@trims.app</span>. Include the
              short link or workspace, what you expected, and the exact message you saw. That
              usually turns a day of back-and-forth into one reply. Paid plans get priority.
            </p>
            <div className="mt-3 flex flex-wrap gap-2">
              <Button asChild className="h-8 gap-1.5 text-[12px]">
                <a href="mailto:info@trims.app">
                  <IconMail className="h-3.5 w-3.5" /> Email support
                </a>
              </Button>
              <Button asChild variant="outline" className="h-8 gap-1.5 border-[var(--border-default)] text-[12px]">
                <Link href="/docs">
                  <IconBook className="h-3.5 w-3.5" /> Product docs
                  <IconExternalLink className="h-3 w-3 text-[var(--text-400)]" />
                </Link>
              </Button>
              <Button asChild variant="outline" className="h-8 gap-1.5 border-[var(--border-default)] text-[12px]">
                <Link href="/api-reference">
                  <IconApi className="h-3.5 w-3.5" /> API reference
                </Link>
              </Button>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}

function CategoryButton({
  active, onClick, label, count, icon: Icon, dim,
}: {
  active: boolean;
  onClick: () => void;
  label: string;
  count: number;
  icon: typeof IconRocket;
  dim?: boolean;
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      aria-current={active ? "true" : undefined}
      className={cn(
        "flex shrink-0 items-center gap-2 rounded-[var(--r-md)] px-2.5 py-1.5 text-[12px] transition-colors lg:w-full",
        active
          ? "bg-[var(--bg-elevated)] text-[var(--text-100)] border border-[var(--border-default)]"
          : "border border-transparent text-[var(--text-300)] hover:bg-[var(--bg-overlay)] hover:text-[var(--text-100)]",
        dim && "opacity-40",
      )}
    >
      <Icon className="h-3.5 w-3.5 shrink-0" />
      <span className="truncate">{label}</span>
      <span className="ml-auto hidden text-[11px] text-[var(--text-400)] lg:inline">{count}</span>
    </button>
  );
}
