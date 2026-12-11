import type { Metadata, Viewport } from "next";
import { GeistSans } from "geist/font/sans";
import { GeistMono } from "geist/font/mono";
import { Plus_Jakarta_Sans } from "next/font/google";
import { ThemeProvider } from "next-themes";
import { QueryProvider } from "@/lib/query-provider";
import { AuthProvider } from "@/lib/auth-context";
import { TourProvider } from "@/components/onboarding/tour-provider";
import { Toaster } from "@/components/ui/sonner";
import { NuqsAdapter } from "nuqs/adapters/next/app";
import { FetchProxy } from "@/components/system/fetch-proxy";
import "./globals.css";

/**
 * Two font families for the whole product, marketing pages included, so the
 * homepage and the dashboard read as one site.
 *
 * Plus Jakarta Sans for all text: geometric enough for dense data tables, with
 * enough warmth in the a, g and k to give headings some personality at large
 * sizes.
 *
 * Geist Mono for numerals, short codes and code blocks. Analytics depends on
 * columns of digits lining up, and a monospace with true tabular figures does
 * that better than a proportional face.
 */
const jakarta = Plus_Jakarta_Sans({
  subsets: ["latin"],
  // 800 is included for display headings. Below 600 the face loses the
  // distinctiveness it was picked for.
  weight: ["400", "500", "600", "700", "800"],
  variable: "--font-jakarta",
  display: "swap",
});

// Keep the browser/search title descriptive, with a separate social preview title.
// WhatsApp renders og:title using its own bold preview styling, not HTML/Markdown.
const TITLE = "TRIMS - URL Shortener with Geo Targeting & Link Analytics";
const SHARE_TITLE = "Made by Zayd";
const DESCRIPTION =
  "Short links that route by country, device, or A/B split. Shareable dashboards and a custom domain free on every plan.";

export function generateMetadata(): Metadata {
  return {
    // Required for the generated opengraph-image to resolve to an absolute URL.
    // Without it Next emits a relative path and every scraper ignores
    // the image, which looks identical to having no image at all.
    metadataBase: new URL("https://trims.app"),
    title: {
      default: TITLE,
      template: "%s | TRIMS",
    },
    // No "enterprise" wording: the features that word implies, such as SSO and
    // SAML, are not built. The description names what people search for
    // instead.
    description: DESCRIPTION,
    keywords: [
      "url shortener",
      "link management",
      "geo targeting links",
      "link analytics",
      "custom domain short links",
      "qr codes",
      "branded links",
    ],
    authors: [{ name: "TRIMS" }],
    creator: "TRIMS",
    // Declared by hand, unlike the opengraph image below. Next's app/ icon files
    // (app/icon.svg, app/favicon.ico, app/apple-icon.png) compile to route handlers,
    // and @cloudflare/next-on-pages refuses a route without `runtime = 'edge'`, which
    // a static image cannot export. So the files live in public/, which generates no
    // route, and the tags are written here.
    //
    // Order matters to browsers that take the last usable match: the .ico is listed first
    // as the lowest common denominator, the SVG after it so anything modern prefers the
    // vector and stays crisp on a HiDPI tab strip.
    icons: {
      icon: [
        { url: "/favicon.ico", sizes: "32x32" },
        { url: "/icon.svg", type: "image/svg+xml" },
      ],
      // iOS ignores SVG for home-screen icons entirely, so this one has to be the PNG.
      apple: [{ url: "/apple-icon.png", sizes: "180x180", type: "image/png" }],
    },
    openGraph: {
      type: "website",
      locale: "en_US",
      url: "https://trims.app",
      title: SHARE_TITLE,
      description: DESCRIPTION,
      siteName: "TRIMS",
      // No `images` here on purpose: src/app/opengraph-image.tsx supplies both
      // og:image and twitter:image through Next's file convention. Declaring
      // them here as well emits duplicate tags and scrapers pick unpredictably.
    },
    twitter: {
      card: "summary_large_image",
      title: SHARE_TITLE,
      description: DESCRIPTION,
    },
    robots: {
      index: true,
      follow: true,
    },
  };
}

export const viewport: Viewport = {
  // One colour, the page's own (--bg-base in the light theme).
  //
  // This had a second, near-black entry for `prefers-color-scheme: dark`. But the
  // site is light-only, nothing ever switches the theme, so on a phone set to
  // dark mode the browser painted its toolbar, and on iOS the strip behind the
  // status bar and the overscroll area, black above a light page.
  themeColor: "#F7F8FA",
  width: "device-width",
  initialScale: 1,
  // No maximumScale / userScalable: they blocked pinch-zoom on every page,
  // which low-vision users rely on (WCAG 1.4.4). The cost is that iOS
  // Safari zooms in when a field with text under 16px is focused; being able
  // to zoom at all matters more.
};

export default function RootLayout({
  children,
}: {
  children: React.ReactNode;
}) {
  return (
    <html
      lang="en"
      suppressHydrationWarning
      className={`${GeistSans.variable} ${GeistMono.variable} ${jakarta.variable} light antialiased`}
    >
      <body className="min-h-screen bg-[var(--bg-base)] font-sans text-[var(--text-100)]">
        <FetchProxy />
        <ThemeProvider
          attribute="class"
          defaultTheme="light"
          enableSystem
          disableTransitionOnChange
        >
          <NuqsAdapter>
            <QueryProvider>
              <AuthProvider>
                <TourProvider>
                  {children}
                  <Toaster richColors position="bottom-right" />
                </TourProvider>
              </AuthProvider>
            </QueryProvider>
          </NuqsAdapter>
        </ThemeProvider>
      </body>
    </html>
  );
}
