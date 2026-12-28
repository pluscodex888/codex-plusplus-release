package nativewss

// NewNativeDialer remains present on unsupported builds so callers can keep a
// single wiring path. It is always fail-closed and never loads a replacement
// transport.
func NewNativeDialer(path, expectedSHA, profile, userAgent string) (Dialer, error) {
	return nil, ErrUnavailable
}

func NewNativeDialerFromEnv() (Dialer, error) { return nil, ErrUnavailable }
