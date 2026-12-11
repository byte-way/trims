"use client";

import React, { useState, useEffect, useCallback, useId, useRef } from 'react';
import Link from 'next/link';
import {
  IconAlertTriangle, IconArrowRight, IconCheck,
  IconChevronDown, IconCopy, IconLink,
} from '@tabler/icons-react';
import { motion, AnimatePresence } from 'framer-motion';
import { backendUrl } from '@/lib/backend';
import { grotesk } from '@/components/marketing/palette';
import { withScheme } from './with-scheme';
import styles from './hero-shortener.module.css';

export interface ShortenQuota {
  limit: number;
  used: number;
  remaining: number;
  window: "hour" | "day";
  resetAt?: string;
  exceeded: boolean;
  anonymous: boolean;
  unlimited: boolean;
}

function formatResetIn(resetAt: string): string {
  const ms = new Date(resetAt).getTime() - Date.now();
  if (!Number.isFinite(ms) || ms <= 0) return "shortly";
  const mins = Math.ceil(ms / 60000);
  if (mins < 60) return `in ${mins}m`;
  const hours = Math.floor(mins / 60);
  const rem = mins % 60;
  return rem ? `in ${hours}h ${rem}m` : `in ${hours}h`;
}

export function HeroShortener() {
  const [url, setUrl] = useState("");
  const [alias, setAlias] = useState("");
  const [result, setResult] = useState("");
  const [error, setError] = useState("");
  const [copied, setCopied] = useState(false);
  const [copyError, setCopyError] = useState("");
  const [shortening, setShortening] = useState(false);
  const [quota, setQuota] = useState<ShortenQuota | null>(null);
  const formId = useId();
  const copyTimer = useRef<ReturnType<typeof setTimeout> | null>(null);

  const refreshQuota = useCallback(async () => {
    try {
      const res = await fetch(backendUrl("/api/shorten/quota"), { credentials: "include" });
      if (!res.ok) return;
      setQuota((await res.json()) as ShortenQuota);
    } catch {
      /* a missing counter must never block the form */
    }
  }, []);

  useEffect(() => { refreshQuota(); }, [refreshQuota]);
  useEffect(() => () => {
    if (copyTimer.current) clearTimeout(copyTimer.current);
  }, []);

  const handleShorten = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!url.trim()) return;
    const destination = withScheme(url);
    if (destination !== url) setUrl(destination);
    setShortening(true);
    setError("");
    setResult("");
    setCopied(false);
    setCopyError("");
    if (copyTimer.current) clearTimeout(copyTimer.current);
    try {
      const res = await fetch(backendUrl("/api/shorten"), { method: "POST", headers: { "Content-Type": "application/json" }, credentials: "include", body: JSON.stringify({ url: destination, customCode: alias.trim() || undefined }) });
      const data = await res.json().catch(() => null);
      if (res.ok && data) {
        setResult(data.shortUrl ?? `https://trims.app/${data.shortCode}`);
      } else if (res.status === 429 && data?.code === "link_quota_exceeded") {
        setQuota({
          limit: data.limit, used: data.used, remaining: data.remaining,
          window: data.window, resetAt: data.resetAt, exceeded: true,
          anonymous: data.anonymous, unlimited: false,
        });
        setError(
          data.anonymous
            ? `You've used all ${data.limit} free links for now${data.resetAt ? `. One frees up ${formatResetIn(data.resetAt)}` : ""}. Sign up for unlimited links.`
            : data.error || "You've reached your link limit for now.",
        );
      } else if (res.status === 429) {
        setError((data && data.error) || "Too many requests just now: please try again shortly.");
      } else {
        setError((data && (data.error || data.message)) || "Couldn't shorten that link. Please check the URL and try again.");
      }
    } catch {
      setError("Network error: please check your connection and try again.");
    }
    setShortening(false); setCopied(false);
    refreshQuota();
  };
  const copy = async (e: React.MouseEvent) => {
    e.preventDefault(); e.stopPropagation();
    if (!result) return;
    setCopyError("");
    try {
      await navigator.clipboard.writeText(result);
      setCopied(true);
      if (copyTimer.current) clearTimeout(copyTimer.current);
      copyTimer.current = setTimeout(() => setCopied(false), 1800);
    } catch {
      setCopied(false);
      setCopyError("Your browser couldn't copy the link. Select it above and copy it manually.");
    }
  };

  return (
    <form onSubmit={handleShorten} noValidate className={styles.form} style={grotesk} aria-busy={shortening}>
      <div className={styles.labelRow}>
        <label htmlFor={`${formId}-url`} className={styles.label}>Destination URL</label>
        <span className={styles.hint}>No signup needed</span>
      </div>
      <div className={styles.primaryRow}>
        <div className={styles.field}>
          <IconLink className={styles.fieldIcon} aria-hidden="true" />
          <input
            id={`${formId}-url`}
            type="url"
            inputMode="url"
            autoComplete="url"
            value={url}
            onChange={(event) => setUrl(event.target.value)}
            placeholder="Paste your long URL"
            className={styles.input}
          />
        </div>
        <button type="submit" disabled={shortening || !url.trim()} className={styles.submit}>
          {shortening ? (
            <><span className={styles.spinner} aria-hidden="true" /> Shortening…</>
          ) : (
            <>Shorten link <IconArrowRight size={17} aria-hidden="true" /></>
          )}
        </button>
      </div>

      <div className={styles.metaRow}>
        <details className={styles.customize}>
          <summary className={styles.customizeToggle}>
            <IconChevronDown size={15} aria-hidden="true" />
            <span>Customize link <span className={styles.optional}>(optional)</span></span>
          </summary>
          <div className={styles.aliasPanel}>
            <label htmlFor={`${formId}-alias`} className={styles.label}>Custom link</label>
            <div className={styles.field}>
              <span className={styles.prefix}>trims.app/</span>
              <input
                id={`${formId}-alias`}
                type="text"
                autoCapitalize="none"
                autoCorrect="off"
                spellCheck={false}
                value={alias}
                onChange={(event) => setAlias(event.target.value)}
                placeholder="your-brand"
                className={styles.input}
              />
            </div>
          </div>
        </details>

        {quota && quota.anonymous && !quota.unlimited && quota.limit > 0 && (
          <div className={styles.quota}>
            <p className={styles.quotaSummary}>
              <span><strong>{Math.min(quota.used, quota.limit)}/{quota.limit}</strong> free links used</span>
              <span className={styles.quotaSeparator} aria-hidden="true">·</span>
              {quota.remaining > 0 ? (
                <span>{quota.remaining} available</span>
              ) : (
                <span>{quota.resetAt ? `Resets ${formatResetIn(quota.resetAt)}` : "Resets soon"}</span>
              )}
            </p>
            {quota.remaining >= 0 && quota.remaining <= 3 && (
              <p className={styles.quotaPrompt}>
                <span>{quota.remaining === 0 ? "Out of free links for now." : `Only ${quota.remaining} left.`}</span>
                <Link href="/signup">Sign up free for unlimited links</Link>
              </p>
            )}
          </div>
        )}
      </div>

      <AnimatePresence>
        {result && (
          <motion.div
            initial={{ opacity: 0, y: 4 }}
            animate={{ opacity: 1, y: 0 }}
            exit={{ opacity: 0 }}
            className={styles.result}
          >
            <p role="status" className={styles.resultTitle}>
              <IconCheck size={16} aria-hidden="true" /> Your link is ready
            </p>
            <div className={styles.resultRow}>
              <input
                readOnly
                aria-label="Your shortened link"
                value={result}
                onFocus={(event) => event.currentTarget.select()}
                onKeyDown={(event) => { if (event.key === "Enter") event.preventDefault(); }}
                className={styles.resultInput}
              />
              <button type="button" onClick={copy} className={styles.copy}>
                {copied ? <IconCheck size={16} aria-hidden="true" /> : <IconCopy size={16} aria-hidden="true" />}
                {copied ? "Copied" : "Copy"}
              </button>
            </div>
            <span className="sr-only" role="status">{copied ? "Link copied to clipboard." : ""}</span>
            {copyError && <p role="alert" className={styles.copyError}>{copyError}</p>}
            <p className={styles.accountPrompt}>
              <Link href="/signup">Create a free account <IconArrowRight size={14} aria-hidden="true" /></Link>
              <span>to organize links and see your analytics.</span>
            </p>
          </motion.div>
        )}
      </AnimatePresence>
      <AnimatePresence>
        {error && (
          <motion.div
            initial={{ opacity: 0, y: 4 }}
            animate={{ opacity: 1, y: 0 }}
            exit={{ opacity: 0 }}
            role="alert"
            className={styles.error}
          >
            <IconAlertTriangle size={18} aria-hidden="true" />
            <p>{error}</p>
          </motion.div>
        )}
      </AnimatePresence>
    </form>
  );
}
