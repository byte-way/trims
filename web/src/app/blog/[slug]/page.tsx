import type { Metadata } from "next";
import { notFound } from "next/navigation";
import Link from "next/link";
import { MarketingShell, serif, Kicker } from "@/components/marketing/marketing-chrome";
import { IconArrowLeft, IconArrowRight, IconClock } from "@tabler/icons-react";
import { POSTS, AUTHOR, getPost, readTime, type Block, type BlogPost } from "@/lib/blog/posts";
import { SITE_NAME, SITE_ORIGIN, absoluteUrl, isoDate, jsonLdString, pageMetadata } from "@/lib/seo";

// Cloudflare Pages (next-on-pages) can't serve the SSG prerender variant of a
// dynamic route (it triggers a duplicated-identifier build error), so render
// this route on the edge runtime. generateStaticParams still enumerates slugs.
export const runtime = "edge";

export function generateStaticParams() {
  return POSTS.map((p) => ({ slug: p.slug }));
}

// Through pageMetadata like every other public page. A bare title and description
// left articles without a canonical URL, and a shared article showed the site-wide
// social card instead of its own title.
export function generateMetadata({ params }: { params: { slug: string } }): Metadata {
  const post = getPost(params.slug);
  if (!post) return { title: "Article not found" };
  return pageMetadata({
    title: post.title,
    description: post.excerpt,
    path: `/blog/${post.slug}`,
    type: "article",
    publishedTime: isoDate(post.date),
  });
}

/**
 * BlogPosting structured data, so search engines read the article as an article:
 * headline, date, author and publisher. Without it a post is just a page, and is
 * not eligible for the article treatment in results.
 */
function articleJsonLd(post: BlogPost) {
  const url = absoluteUrl(`/blog/${post.slug}`);
  const published = isoDate(post.date);
  return {
    "@context": "https://schema.org",
    "@type": "BlogPosting",
    headline: post.title,
    description: post.excerpt,
    url,
    mainEntityOfPage: { "@type": "WebPage", "@id": url },
    ...(published ? { datePublished: published, dateModified: published } : {}),
    articleSection: post.category,
    inLanguage: "en",
    author: { "@type": "Person", name: AUTHOR.name, jobTitle: AUTHOR.role },
    publisher: {
      "@type": "Organization",
      "@id": `${SITE_ORIGIN}/#organization`,
      name: SITE_NAME,
      logo: { "@type": "ImageObject", url: absoluteUrl("/icon.svg") },
    },
  };
}

/**
 * Three more articles to read: the same category first, then the newest of the
 * rest. Links between related posts are how readers (and crawlers) find the
 * older guides; a single "Next up" link left most of the archive one click too deep.
 */
function relatedPosts(post: BlogPost, count = 3): BlogPost[] {
  const others = POSTS.filter((p) => p.slug !== post.slug);
  const same = others.filter((p) => p.category === post.category);
  const rest = others.filter((p) => p.category !== post.category);
  return [...same, ...rest].slice(0, count);
}

function Blocks({ blocks }: { blocks: Block[] }) {
  return (
    <>
      {blocks.map((b, i) => {
        if (b.type === "h2") return <h2 key={i} className="mt-10 mb-3 text-[22px] font-bold tracking-[-0.01em] text-[var(--text-100)]" style={serif}>{b.text}</h2>;
        if (b.type === "quote") return <blockquote key={i} className="my-8 border-l-2 border-[var(--brand)] pl-5 text-[19px] leading-snug text-[var(--text-100)]" style={serif}>{b.text}</blockquote>;
        if (b.type === "ul") return (
          <ul key={i} className="my-5 space-y-2.5">
            {b.items.map((it, j) => (
              <li key={j} className="flex gap-3 text-[16px] leading-[1.7] text-[var(--text-200)]">
                <span className="mt-2.5 h-1.5 w-1.5 shrink-0 rounded-full bg-[var(--brand)]" />{it}
              </li>
            ))}
          </ul>
        );
        return <p key={i} className="my-5 text-[16px] leading-[1.85] text-[var(--text-200)]">{b.text}</p>;
      })}
    </>
  );
}

export default function ArticlePage({ params }: { params: { slug: string } }) {
  const post = getPost(params.slug);
  if (!post) notFound();

  const idx = POSTS.findIndex((p) => p.slug === post.slug);
  const nextPost = POSTS[(idx + 1) % POSTS.length];
  const related = relatedPosts(post, 4).filter((p) => p.slug !== nextPost.slug).slice(0, 3);

  return (
    <MarketingShell>
      <script type="application/ld+json" dangerouslySetInnerHTML={{ __html: jsonLdString(articleJsonLd(post)) }} />
      <article className="mx-auto max-w-2xl px-5 sm:px-6 pt-16 pb-24 sm:pt-20">
        <Link href="/blog" className="mb-8 inline-flex items-center gap-1.5 text-[13px] font-medium text-[var(--text-300)] transition-colors hover:text-[var(--text-100)]">
          <IconArrowLeft className="h-4 w-4" aria-hidden="true" /> Back to blog
        </Link>

        <Kicker>{post.category}</Kicker>
        <h1 className="mt-5" style={{ ...serif, fontWeight: 700, letterSpacing: "-0.025em", lineHeight: 1.08, fontSize: "clamp(30px, 5vw, 46px)" }}>{post.title}</h1>

        <div className="mt-6 flex items-center gap-3 border-b border-[var(--border-subtle)] pb-6 text-[13px] text-[var(--text-300)]">
          <span aria-hidden="true" className="flex h-8 w-8 items-center justify-center rounded-full bg-[var(--bg-overlay)] text-[12px] font-semibold text-[var(--text-300)]">{AUTHOR.initials}</span>
          <div>
            <div className="text-[13px] font-medium text-[var(--text-100)]">{AUTHOR.name}</div>
            <div className="flex items-center gap-1.5 text-[12px] text-[var(--text-300)]">
              <span>{post.date}</span><span>·</span><span className="inline-flex items-center gap-1"><IconClock className="h-3 w-3" aria-hidden="true" />{readTime(post)}</span>
            </div>
          </div>
        </div>

        <div className="mt-2"><Blocks blocks={post.content} /></div>

        {/* Author bio */}
        <div className="mt-12 flex items-start gap-4 rounded-2xl border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-5">
          <span aria-hidden="true" className="flex h-11 w-11 shrink-0 items-center justify-center rounded-full bg-[var(--brand-subtle)] text-[15px] font-semibold text-[var(--brand-soft)]">{AUTHOR.initials}</span>
          <div>
            <div className="text-[15px] font-semibold text-[var(--text-100)]">{AUTHOR.name}</div>
            <div className="text-[12px] text-[var(--text-300)]">{AUTHOR.role}</div>
            <p className="mt-2 text-[14px] leading-relaxed text-[var(--text-300)]">Building TRIMS: a fast, honest link platform with analytics that actually help you decide.</p>
          </div>
        </div>

        {/* Next article */}
        <Link href={`/blog/${nextPost.slug}`} className="group mt-8 flex items-center justify-between rounded-2xl border border-[var(--border-subtle)] p-5 transition-colors hover:border-[var(--border-strong)]">
          <div className="min-w-0">
            <div className="text-[12px] font-semibold uppercase tracking-[0.14em] text-[var(--text-300)]">Next up</div>
            <div className="mt-1 truncate text-[16px] font-semibold text-[var(--text-100)]" style={serif}>{nextPost.title}</div>
          </div>
          <IconArrowRight aria-hidden="true" className="ml-4 h-5 w-5 shrink-0 text-[var(--text-300)] transition-transform group-hover:translate-x-0.5" />
        </Link>

        {/* Keep reading */}
        {related.length > 0 && (
          <nav aria-labelledby="keep-reading" className="mt-10">
            <h2 id="keep-reading" className="text-[12px] font-semibold uppercase tracking-[0.14em] text-[var(--text-300)]">Keep reading</h2>
            <ul className="mt-3 divide-y divide-[var(--border-subtle)] border-y border-[var(--border-subtle)]">
              {related.map((p) => (
                <li key={p.slug}>
                  <Link href={`/blog/${p.slug}`} className="group block py-4">
                    <div className="text-[12px] font-semibold uppercase tracking-[0.12em] text-[var(--text-400)]">{p.category}</div>
                    <div className="mt-1 text-[16px] font-semibold leading-snug text-[var(--text-100)] group-hover:underline" style={serif}>{p.title}</div>
                    <p className="mt-1 text-[14px] leading-relaxed text-[var(--text-300)]">{p.excerpt}</p>
                  </Link>
                </li>
              ))}
            </ul>
          </nav>
        )}
      </article>
    </MarketingShell>
  );
}
