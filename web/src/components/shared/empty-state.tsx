"use client";

import React from "react";
import Link from "next/link";
import { cn } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { IconArrowRight, IconChartBar, IconClick, IconDeviceDesktop, IconFileText, IconFilter, IconLink, IconPlus, IconSearch, IconUsers, IconWorld } from "@tabler/icons-react";

type EmptyStateVariant =
  | "default"
  | "analytics"
  | "links"
  | "campaigns"
  | "reports"
  | "team"
  | "geo"
  | "devices"
  | "search"
  | "funnel";

interface EmptyStateProps {
  variant?: EmptyStateVariant;
  icon?: React.ReactNode | any;
  title?: string;
  description?: string;
  action?: {
    label: string;
    onClick: () => void;
    icon?: any;
  };
  secondaryAction?: {
    label: string;
    href: string;
  };
  actionLabel?: string;
  actionIcon?: any;
  onAction?: () => void;
  secondaryActionLabel?: string;
  onSecondaryAction?: () => void;
  children?: React.ReactNode;
  className?: string;
  compact?: boolean;
}

const VARIANT_CONFIG: Record<EmptyStateVariant, { icon: any; defaultTitle: string; defaultDescription: string }> = {
  default: {
    icon: IconChartBar,
    defaultTitle: "No data yet",
    defaultDescription: "Data will appear here once activity starts.",
  },
  analytics: {
    icon: IconClick,
    defaultTitle: "No analytics data",
    defaultDescription: "Share your links and start tracking clicks to see analytics here.",
  },
  links: {
    icon: IconLink,
    defaultTitle: "No links yet",
    defaultDescription: "Create your first short link to start tracking clicks and managing URLs.",
  },
  campaigns: {
    icon: IconFileText,
    defaultTitle: "No campaigns",
    defaultDescription: "Create campaigns to organize and track multiple links together.",
  },
  reports: {
    icon: IconChartBar,
    defaultTitle: "No reports",
    defaultDescription: "Generate reports to share analytics insights with your team or clients.",
  },
  team: {
    icon: IconUsers,
    defaultTitle: "No team members",
    defaultDescription: "Invite team members to collaborate on links and analytics.",
  },
  geo: {
    icon: IconWorld,
    defaultTitle: "No geo data",
    defaultDescription: "Geographic data will appear once your links receive clicks from different locations.",
  },
  devices: {
    icon: IconDeviceDesktop,
    defaultTitle: "No device data",
    defaultDescription: "Device and browser data will be collected as visitors click your links.",
  },
  search: {
    icon: IconSearch,
    defaultTitle: "No results found",
    defaultDescription: "Try adjusting your search or filters to find what you're looking for.",
  },
  funnel: {
    icon: IconFilter,
    defaultTitle: "No funnel data",
    defaultDescription: "Set up funnel tracking to visualize conversion paths through your links.",
  },
};

function isComponentLike(value: unknown): value is React.ComponentType<any> {
  if (typeof value === "function") return true;
  // React.forwardRef / React.memo / React.lazy return objects with $$typeof
  if (typeof value === "object" && value !== null && "$$typeof" in value) return true;
  return false;
}

function renderEmptyStateIcon(icon: React.ReactNode | any, className: string) {
  if (React.isValidElement(icon)) {
    return React.cloneElement(icon as React.ReactElement<{ className?: string }>, {
      className: cn((icon as React.ReactElement<{ className?: string }>).props.className, className),
    });
  }
  if (isComponentLike(icon)) {
    const IconComponent = icon;
    return <IconComponent className={className} />;
  }
  return <span className={className}>{String(icon ?? "")}</span>;
}

export function EmptyState({
  variant = "default",
  icon,
  title,
  description,
  action,
  secondaryAction,
  actionLabel,
  actionIcon: ActionIcon,
  onAction,
  secondaryActionLabel,
  onSecondaryAction,
  children,
  className,
  compact = false,
}: EmptyStateProps) {
  const config = VARIANT_CONFIG[variant];
  const Icon = icon ?? config.icon;
  const resolvedActionLabel = actionLabel ?? action?.label;
  const ResolvedActionIcon = ActionIcon ?? action?.icon;
  const resolvedOnAction = onAction ?? action?.onClick;
  const resolvedSecondaryActionLabel = secondaryActionLabel ?? secondaryAction?.label;
  const resolvedSecondaryActionHref = secondaryAction?.href;

  if (compact) {
    return (
      <div className={cn("flex flex-col items-center justify-center text-center py-8 gap-3", className)}>
        <div className="flex h-10 w-10 items-center justify-center rounded-full bg-secondary">
          {renderEmptyStateIcon(Icon, "h-5 w-5 text-muted-foreground")}
        </div>
        <div>
          <p className="text-sm font-medium">{title ?? config.defaultTitle}</p>
          <p className="text-xs text-muted-foreground mt-0.5 max-w-xs">{description ?? config.defaultDescription}</p>
        </div>
        {resolvedOnAction && resolvedActionLabel && (
          <Button size="sm" className="gap-1.5 text-xs h-8" onClick={resolvedOnAction}>
            {ResolvedActionIcon && <ResolvedActionIcon className="h-3.5 w-3.5" />}
            {resolvedActionLabel}
          </Button>
        )}
      </div>
    );
  }

  return (
    <div className={cn("flex flex-col items-center justify-center py-16 px-4 text-center", className)}>
        {/* Icon container */}
        <div className="mb-4 flex h-16 w-16 items-center justify-center rounded-full bg-muted">
          {renderEmptyStateIcon(Icon, "h-6 w-6 text-muted-foreground")}
        </div>

        {/* Text */}
        <div className="max-w-sm">
          <h3 className="mb-2 text-lg font-medium text-foreground">{title ?? config.defaultTitle}</h3>
          <p className="mb-6 text-sm text-muted-foreground">
            {description ?? config.defaultDescription}
          </p>
        </div>

        {/* Children / CTA */}
        {children}

        {resolvedOnAction && resolvedActionLabel && (
          <Button className="gap-1.5" onClick={resolvedOnAction}>
            {ResolvedActionIcon ? <ResolvedActionIcon className="h-4 w-4" /> : <IconPlus className="h-4 w-4" />}
            {resolvedActionLabel}
          </Button>
        )}

        {resolvedSecondaryActionHref && resolvedSecondaryActionLabel && (
          <Link href={resolvedSecondaryActionHref} className="mt-3 text-sm text-muted-foreground underline underline-offset-4">
            {resolvedSecondaryActionLabel}
          </Link>
        )}

        {!resolvedSecondaryActionHref && onSecondaryAction && secondaryActionLabel && (
          <button type="button" className="mt-3 flex items-center gap-1.5 text-[12px] text-[var(--text-200)] hover:text-[var(--text-100)] transition-colors" onClick={onSecondaryAction}>
            {secondaryActionLabel}
            <IconArrowRight size={14} stroke={1.5} />
          </button>
        )}
    </div>
  );
}
