package common

// Transform returns bodies/events to forward, including preserved originals on
// optional publication failure. Finish flushes any bounded pending stream data.
type ClientHistoryResponseTransform interface {
	Transform(raw []byte, stream bool) ([][]byte, error)
	Finish() [][]byte
}
