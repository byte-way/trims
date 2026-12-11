'use client'

// Cloudflare Pages (next-on-pages) requires dynamic routes to run on the edge runtime.
export const runtime = 'edge'

import { useParams } from 'next/navigation'
import { useQuery } from '@tanstack/react-query'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Skeleton } from '@/components/ui/skeleton'
import { Button } from '@/components/ui/button'
import { ClickChart } from '@/components/shared/click-chart'
import { DataTable } from '@/components/analytics/breakdown-table'
import { EmptyState } from '@/components/shared/empty-state'
import { IconAlertTriangle, IconLink, IconTrendingUp } from '@tabler/icons-react'

interface SharedAnalytics {
  link: {
    title: string
    shortCode: string
    shortUrl: string
    destination: string
    createdAt: string
  }
  analytics: {
    totalClicks: number
    uniqueVisitors: number
    daily: Array<{ date: string; clicks: number; unique_visitors: number }>
    countries: Array<{ country: string; clicks: number; pct: number }>
    referrers: Array<{ referrer: string; clicks: number; pct: number }>
  }
}

export default function PublicAnalyticsPage() {
  const params = useParams()
  const token = params.token as string

  const { data, isLoading, error } = useQuery({
    queryKey: ['shared-analytics', token],
    queryFn: async () => {
      const res = await fetch(`/api/analytics/share/${encodeURIComponent(token)}`)
      if (!res.ok) throw new Error('Failed to fetch analytics')
      return res.json() as Promise<SharedAnalytics>
    },
  })

  if (isLoading) {
    return (
      <div className="min-h-screen bg-gray-50 p-4 md:p-8">
        <div className="max-w-4xl mx-auto space-y-6">
          <Skeleton className="h-8 w-48" />
          <Skeleton className="h-32 w-full" />
          <Skeleton className="h-64 w-full" />
        </div>
      </div>
    )
  }

  if (error || !data) {
    return (
      <div className="min-h-screen bg-gray-50 flex items-center justify-center p-4">
        <Card className="max-w-md w-full">
          <CardContent className="pt-6 text-center">
            <div className="h-12 w-12 rounded-full bg-red-50 flex items-center justify-center mx-auto mb-4">
              <IconAlertTriangle className="h-6 w-6 text-red-500" />
            </div>
            {/* h1, not h3: it is the only heading on the page. */}
            <h1 className="text-lg font-semibold text-gray-900 mb-2">Analytics not available</h1>
            <p className="text-sm text-gray-500">
              This analytics page is no longer available or the link has expired.
            </p>
          </CardContent>
        </Card>
      </div>
    )
  }

  const { link, analytics } = data
  const chartData = analytics.daily.map((d) => ({
    date: d.date,
    clicks: d.clicks,
    unique: d.unique_visitors,
  }))

  return (
    <div className="min-h-screen bg-gray-50 p-4 md:p-8">
      <div className="max-w-4xl mx-auto space-y-6">
        {/* Header */}
        <div className="space-y-2">
          <h1 className="text-2xl font-bold text-gray-900">{link.title || link.shortCode}</h1>
          <p className="text-sm text-gray-500">{link.shortUrl}</p>
        </div>

        {/* KPI Cards */}
        <div className="grid gap-4 sm:grid-cols-2">
          <Card>
            <CardContent className="pt-6">
              <div className="flex items-center gap-3">
                <div className="h-10 w-10 rounded-lg bg-[var(--bg-elevated)] flex items-center justify-center">
                  <IconTrendingUp className="h-5 w-5 text-[var(--brand)]" />
                </div>
                <div>
                  <p className="text-xs text-gray-500 uppercase tracking-wider">Total Clicks</p>
                  <p className="text-2xl font-bold">{analytics.totalClicks.toLocaleString()}</p>
                </div>
              </div>
            </CardContent>
          </Card>
          <Card>
            <CardContent className="pt-6">
              <div className="flex items-center gap-3">
                <div className="h-10 w-10 rounded-lg bg-blue-50 flex items-center justify-center">
                  <IconLink className="h-5 w-5 text-blue-600" />
                </div>
                <div>
                  <p className="text-xs text-gray-500 uppercase tracking-wider">Unique Visitors</p>
                  <p className="text-2xl font-bold">{analytics.uniqueVisitors.toLocaleString()}</p>
                </div>
              </div>
            </CardContent>
          </Card>
        </div>

        {/* Click Chart */}
        <Card>
          <CardHeader>
            <CardTitle className="text-base">Clicks Over Time</CardTitle>
            <CardDescription>Clicks and unique visitors</CardDescription>
          </CardHeader>
          <CardContent>
            {chartData.length > 0 ? (
              <div className="h-[300px]">
                <ClickChart data={chartData} period="30d" />
              </div>
            ) : (
              <EmptyState variant="analytics" compact title="No data yet" />
            )}
          </CardContent>
        </Card>

        {/* Referrers */}
        <Card>
          <CardHeader>
            <CardTitle className="text-base">Top Referrers</CardTitle>
            <CardDescription>Where traffic comes from</CardDescription>
          </CardHeader>
          <CardContent>
            <DataTable
              columns={[
                { key: 'referrer', label: 'Referrer' },
                { key: 'clicks', label: 'Clicks', align: 'right' },
                { key: 'percentage', label: '%', align: 'right' },
              ]}
              data={
                analytics.referrers.slice(0, 10).map((r) => ({
                  referrer: r.referrer || 'Direct',
                  clicks: r.clicks.toLocaleString(),
                  percentage: `${r.pct.toFixed(1)}%`,
                })) ?? []
              }
              isLoading={isLoading}
            />
          </CardContent>
        </Card>

        {/* Countries */}
        <Card>
          <CardHeader>
            <CardTitle className="text-base">Top Locations</CardTitle>
            <CardDescription>Clicks by country</CardDescription>
          </CardHeader>
          <CardContent>
            <DataTable
              columns={[
                { key: 'country', label: 'Country' },
                { key: 'clicks', label: 'Clicks', align: 'right' },
                { key: 'percentage', label: '%', align: 'right' },
              ]}
              data={
                analytics.countries.slice(0, 10).map((c) => ({
                  country: c.country,
                  clicks: c.clicks.toLocaleString(),
                  percentage: `${c.pct.toFixed(1)}%`,
                })) ?? []
              }
              isLoading={isLoading}
            />
          </CardContent>
        </Card>

        {/* Footer */}
        <div className="text-center text-sm text-gray-500 pt-8 pb-4">
          Powered by{' '}
          <a href="https://trims.app" className="text-[var(--brand)] hover:underline">
            TRIMS
          </a>
        </div>
      </div>
    </div>
  )
}
