// Headers the backend's internal/clientip package honours when the secret
// matches. Needed because Cloudflare replaces CF-Connecting-IP on a Worker
// subrequest with the Worker's own address, so a proxied short link would
// otherwise attribute every click to a Cloudflare datacenter IP, which also
// trips the VPN/proxy classifier, since Cloudflare's ASN is in the datacenter
// list.
//
// Shared by src/middleware.ts and src/edge-entry.ts. Both forward short links to
// the Go origin, and a name that drifted in only one of them would turn
// every click it handles into a Cloudflare datacenter IP.
export const HEADER_EDGE_SECRET = "x-trims-edge-secret";
export const HEADER_CLIENT_IP = "x-trims-client-ip";
