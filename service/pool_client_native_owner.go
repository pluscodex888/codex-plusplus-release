package service

// PoolClientNativeCompactRequestKey is set only by authenticated server-side
// client-history preparation. A client-native writer needs the outer signed
// pool owner even though it shares the legacy compaction execution flag.
// This key only selects that owner; normal model, token, manifest, digest and
// signed receipt checks still authorize and settle every actual dispatch.
const PoolClientNativeCompactRequestKey = "pool_client_native_compact_request"
