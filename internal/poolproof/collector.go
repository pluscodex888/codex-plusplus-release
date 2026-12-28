package poolproof

import (
	"context"
	"sync"
)

type collectorKey struct{}

// DeliveredImage contains only facts observed in a completed original image response.
type DeliveredImage struct {
	Size    string
	Quality string
}

// Completion belongs to one collector's latest original HTTP request, never a
// previous successful request from the catalog proof store.
type Completion struct {
	Binding
	UpstreamModel    string
	Capabilities     []string
	Images           []DeliveredImage
	Complete, Failed bool
	RequestSequence  uint64
}

type Collector struct {
	mu           sync.Mutex
	current      Completion
	imageRequest *ImageValidation
}

func WithCollector(ctx context.Context) (context.Context, *Collector) {
	if ctx == nil {
		ctx = context.Background()
	}
	collector := &Collector{}
	return context.WithValue(ctx, collectorKey{}, collector), collector
}

func CollectorFromContext(ctx context.Context) *Collector {
	if ctx == nil {
		return nil
	}
	collector, _ := ctx.Value(collectorKey{}).(*Collector)
	return collector
}

func (c *Collector) Snapshot() Completion {
	if c == nil {
		return Completion{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	result := c.current
	result.Capabilities = append([]string(nil), result.Capabilities...)
	result.Images = append([]DeliveredImage(nil), result.Images...)
	return result
}

func (c *Collector) begin(binding Binding, model string, sequence uint64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.imageRequest = nil
	c.current = Completion{Binding: binding, UpstreamModel: model, RequestSequence: sequence}
}

func (c *Collector) finish(sequence uint64, caps []string, complete bool, images ...DeliveredImage) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.current.RequestSequence != sequence {
		return
	}
	c.current.Capabilities = append([]string(nil), caps...)
	c.current.Images = append([]DeliveredImage(nil), images...)
	c.current.Complete, c.current.Failed = complete, !complete
}

// A direct executor can validate its original body without a pool observer.
// Only retain delivered image facts for that request, never eligibility or a
// signed transport binding on behalf of an unobserved request.
func (c *Collector) startImageRequest(v *ImageValidation) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.imageRequest = v
	c.current.Images = nil
}

func (c *Collector) finishImageRequest(v *ImageValidation, images []DeliveredImage) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.imageRequest == v && c.current.RequestSequence == 0 {
		c.current.Images = append([]DeliveredImage(nil), images...)
	}
}
