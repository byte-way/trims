package analytics

// SQL fragments shared by every analytics producer.
//
// These exist because the same dimension was being expressed differently in each
// handler, and the differences were not stylistic: they changed the numbers. Two
// definitions of one metric mean at least one of them is wrong, and the user has no
// way to tell which panel to believe.

// ReferrerHostSQL reduces a stored referer URL to the host a user would recognise, so
// referrers group the way they are displayed. Grouping on the raw URL while the
// frontend shows only the host would list one domain several times under an identical
// label, and split that source's share across the rows.
//
// Mirrors normalizeReferrer() in
// web/src/components/analytics/viz/referrer-icons.tsx: strip the scheme, cut at the
// first /?#, drop any port, drop a leading "www.". If the two drift apart, rows group
// one way and are labelled another, so TestReferrerHostSQLMatchesFrontend pins them
// together.
func ReferrerHostSQL(col string) string {
	return `CASE WHEN COALESCE(` + col + `, '') = '' THEN 'Direct' ELSE
		regexp_replace(
			regexp_replace(
				regexp_replace(
					regexp_replace(lower(` + col + `), '^[a-z][a-z0-9+.-]*://', ''),
				'[/?#].*$', ''),
			':[0-9]+$', ''),
		'^www\.', '')
	END`
}

// UnknownableSQL groups NULL and empty string under a single "Unknown" label.
//
// COALESCE(col,'Unknown') catches only NULL, but the ingester stores an empty string
// when a request carries no such header, most often Accept-Language, which bots
// usually omit. Without NULLIF those rows would form their own group with no label.
func UnknownableSQL(col string) string {
	return `COALESCE(NULLIF(` + col + `, ''), 'Unknown')`
}
