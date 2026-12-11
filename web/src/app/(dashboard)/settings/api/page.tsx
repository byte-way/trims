"use client";

import { useEffect } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { IconArrowRight, IconKey } from "@tabler/icons-react";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";

/**
 * API keys are managed at /api-tokens. This route stays so old links and
 * bookmarks still arrive somewhere useful: it forwards there and shows a link
 * in case the redirect is slow.
 */
export default function ApiSettingsMovedPage() {
  const router = useRouter();

  useEffect(() => {
    router.replace("/api-tokens");
  }, [router]);

  return (
    <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)]">
      <CardContent className="flex flex-col gap-3 p-5 sm:flex-row sm:items-center sm:justify-between">
        <div className="flex items-start gap-3">
          <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]">
            <IconKey className="h-4 w-4" />
          </div>
          <div>
            <p className="text-sm font-medium text-[var(--text-100)]">API keys have moved</p>
            <p className="mt-0.5 text-xs text-[var(--text-300)]">
              Create, view and revoke API tokens on the API Tokens page. Taking you there now.
            </p>
          </div>
        </div>
        <Button asChild size="sm" className="h-8 gap-1.5 text-xs bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)] shrink-0">
          <Link href="/api-tokens">
            Open API Tokens <IconArrowRight className="h-3.5 w-3.5" />
          </Link>
        </Button>
      </CardContent>
    </Card>
  );
}
