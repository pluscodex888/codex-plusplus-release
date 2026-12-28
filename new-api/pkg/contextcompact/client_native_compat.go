package contextcompact

// ClientNativeDomainVersion separates this credential-domain HMAC from all
// other uses of the host's encryption key. NativeDomain stores only the lower
// hex SHA-256 result; a future algorithm must use a different domain tag and
// therefore miss old fingerprints instead of silently widening compatibility.
const ClientNativeDomainVersion = "client-native-credential-domain-v1"

// WithNativeDomain binds a host-verified final-send credential domain to this
// exact completed native result. The host must verify the actual authenticated
// route, invocation and final request before calling this method: a hex string
// alone is not proof. Cycle/source identity and both result digests are checked;
// no source body is loaded, no model work is requested and no lane is reset.
func (s ClientCycle) WithNativeDomain(expectedDelivery, expectedOutput, domain string) (ClientCycle, error) {
	if s.Validate() != nil || s.Native.Status != "ready" || !validClientDigest(domain) ||
		!validClientDigest(expectedDelivery) || !validClientDigest(expectedOutput) ||
		s.Native.DeliverySHA256 != expectedDelivery || s.Native.OutputSHA256 != expectedOutput ||
		s.Native.NativeDomain != "" && s.Native.NativeDomain != domain {
		return ClientCycle{}, ErrClientCycleConflict
	}
	next := s
	next.Native.NativeDomain = domain
	// Clone and validate after adding metadata, including the total size bound.
	// Only value fields changed before cloning; caller-owned items stay intact.
	return cloneClientCycle(next)
}
