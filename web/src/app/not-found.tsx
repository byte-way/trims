import Link from "next/link";
import { Button } from "@/components/ui/button";
import { IconArrowLeft, IconHome } from "@tabler/icons-react";

export default function NotFound() {
  return (
    <div className="min-h-screen bg-background flex items-center justify-center px-6">
      <div className="max-w-md w-full text-center">
        {/* 404 Display */}
        <div className="relative mb-8">
          <div className="text-[150px] font-bold text-muted-foreground/10 select-none leading-none">
            404
          </div>
          <div className="absolute inset-0 flex items-center justify-center">
            <div className="text-6xl font-bold text-foreground">404</div>
          </div>
        </div>

        {/* Message */}
        <h1 className="text-2xl font-bold mb-2">Page not found</h1>
        <p className="text-muted-foreground mb-8">
          The page you&apos;re looking for doesn&apos;t exist or has been moved.
        </p>

        {/* Actions */}
        <div className="flex flex-col sm:flex-row items-center justify-center gap-3">
          <Button asChild className="gap-2 bg-primary text-primary-foreground hover:bg-primary/90">
            <Link href="/dashboard">
              <IconHome className="h-4 w-4" />
              Go to Dashboard
            </Link>
          </Button>
          <Button variant="outline" asChild className="gap-2">
            <Link href="/">
              <IconArrowLeft className="h-4 w-4" />
              Back to Home
            </Link>
          </Button>
        </div>

        {/* Public recovery links also make the real 404 body useful to agents. */}
        <div className="mt-12 pt-8 border-t border-border">
          <p className="text-sm text-muted-foreground mb-4">Public recovery links:</p>
          <div className="flex flex-wrap items-center justify-center gap-4 text-sm">
            <Link href="/docs" className="text-primary hover:text-primary transition-colors">
              Documentation
            </Link>
            <Link href="/sitemap.xml" className="text-primary hover:text-primary transition-colors">
              Sitemap
            </Link>
            <Link href="/llms.txt" className="text-primary hover:text-primary transition-colors">
              llms.txt
            </Link>
            <a href="https://api.trims.app/openapi.json" className="text-primary hover:text-primary transition-colors">
              OpenAPI
            </a>
          </div>
        </div>
      </div>
    </div>
  );
}
