package egress

// Failure keeps the transport error fields consumed by the event logger.
type Failure struct {
	Category, Name, Message string
	Code                    int
}

func (f *Failure) Summary() string {
	if f == nil {
		return ""
	}
	return f.Category
}
func (f *Failure) Error() string { return f.Summary() }
func (f *Failure) Detail() string {
	if f == nil {
		return ""
	}
	return f.Name
}

const (
	FailureDNS      = "dns"
	FailureTCP      = "tcp"
	FailureReset    = "reset"
	FailureTLS      = "tls"
	FailureProxy    = "proxy"
	FailureTimeout  = "timeout"
	FailureOffline  = "offline"
	FailureQUIC     = "quic"
	FailureHTTP2    = "http2"
	FailureCanceled = "canceled"
	FailureOther    = "other"
)
