package poolproof

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/responsescompat"
	"github.com/tidwall/gjson"
)

type imageValidationKey struct{}

// ImageValidation is scoped to one physical Images HTTP request. The
// authenticated observer supplies the result when present. Otherwise the
// executor feeds the same parser before signing successful image delivery.
type ImageValidation struct {
	mu       sync.Mutex
	ctx      context.Context
	parser   *parser
	sequence uint64
	finished bool
	valid    bool
}

func WithImageValidation(ctx context.Context, edit, stream bool, limit ...int) (context.Context, *ImageValidation) {
	protocol := imageGeneration
	if edit {
		protocol = imageEdit
	}
	v := &ImageValidation{ctx: ctx, parser: newParser(protocol, stream)}
	if len(limit) == 1 && limit[0] > 0 {
		v.parser.imageLimit = limit[0]
	}
	CollectorFromContext(ctx).startImageRequest(v)
	return context.WithValue(ctx, imageValidationKey{}, v), v
}

func bindImageValidation(ctx context.Context, protocol string, sequence uint64) *ImageValidation {
	v, _ := ctx.Value(imageValidationKey{}).(*ImageValidation)
	if v == nil || v.parser.protocol != protocol {
		return nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.sequence, v.finished, v.valid = sequence, false, false
	return v
}

func (v *ImageValidation) observed(sequence uint64, complete bool, stream bool) {
	if v == nil {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.sequence == sequence && !v.finished {
		v.finished, v.valid = true, complete && stream == v.parser.stream
	}
}

func (v *ImageValidation) Consume(chunk []byte) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.sequence == 0 && !v.finished {
		v.parser.consume(chunk)
	}
}

// Finish is called only after the upstream response reaches EOF.
func (v *ImageValidation) Finish() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.ctx.Err(); err != nil {
		return err
	}
	if v.sequence == 0 && !v.finished {
		_, v.valid = v.parser.result()
		v.finished = true
		if v.valid {
			CollectorFromContext(v.ctx).finishImageRequest(v, v.parser.images)
		}
	}
	if !v.finished || !v.valid {
		return errors.New("Images API did not deliver a complete verified image")
	}
	return nil
}

const (
	imageGeneration = "image_generation"
	imageEdit       = "image_edit"
	// A provider's 4K image can exceed the text/SSE observer's 2 MiB budget.
	maxImageEnvelope = 128 << 20
)

// ImageRequestModel reads the exact JSON or multipart model without consuming
// the request. A missing, ambiguous, or unsupported body has no model identity.
func ImageRequestModel(r *http.Request) string {
	if r.GetBody == nil || r.ContentLength > maxImageEnvelope {
		return ""
	}
	body, err := r.GetBody()
	if err != nil {
		return ""
	}
	defer body.Close()
	input := &io.LimitedReader{R: body, N: maxImageEnvelope + 1}
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return ""
	}
	var model string
	switch mediaType {
	case "application/json":
		raw, err := io.ReadAll(input)
		if err != nil || input.N == 0 || responsescompat.ValidateImageProjectionJSON(raw) != nil {
			return ""
		}
		field := gjson.GetBytes(raw, "model")
		if field.Type != gjson.String {
			return ""
		}
		model = field.Str
	case "multipart/form-data":
		reader := multipart.NewReader(input, params["boundary"])
		found := false
		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				return ""
			}
			if part.FormName() != "model" {
				continue
			}
			if found || part.FileName() != "" {
				return ""
			}
			value, err := io.ReadAll(io.LimitReader(part, 1025))
			if err != nil || len(value) > 1024 {
				return ""
			}
			model, found = string(value), true
		}
	default:
		return ""
	}
	if input.N == 0 || strings.TrimSpace(model) != model {
		return ""
	}
	return model
}

// The observer sees original Images API payloads before any Responses/SSE
// projection. Neither a partial preview nor an unverified URL proves delivery.
func (p *parser) parseImage(raw []byte) {
	if bytes.Equal(raw, []byte("[DONE]")) {
		if !p.stream || !p.terminal || p.doneMarker {
			p.failed = true
		}
		p.doneMarker = true
		return
	}
	if p.doneMarker || responsescompat.ValidateImageProjectionJSON(raw) != nil {
		p.failed = true
		return
	}
	root := gjson.ParseBytes(raw)
	failure, status, kind := root.Get("error"), root.Get("status"), root.Get("type")
	if !root.IsObject() || (failure.Exists() && failure.Type != gjson.Null) ||
		(status.Exists() && (status.Type != gjson.String || status.Str != "completed")) {
		p.failed = true
		p.failureStatus = nativeFailureStatus(raw)
		return
	}
	if p.stream {
		if kind.Str == p.protocol+".partial_image" {
			p.terminal = false
			return
		}
		if kind.Str != p.protocol+".completed" || !p.addImage(root, root) {
			p.failed = true
			return
		}
	} else {
		data := root.Get("data")
		items := data.Array()
		if kind.Exists() || !data.IsArray() || len(items) == 0 {
			p.failed = true
			return
		}
		for _, item := range items {
			if !p.addImage(item, root) {
				p.failed = true
				return
			}
		}
	}
	p.terminal, p.caps[imageGeneration] = true, true
}

func (p *parser) addImage(item, root gjson.Result) bool {
	pixels := item.Get("b64_json")
	if !item.IsObject() || pixels.Type != gjson.String || pixels.Str == "" {
		return false
	}
	if p.stream {
		// A repeated native terminal must never create another usage unit.
		digest := sha256.Sum256([]byte(pixels.Str))
		key := "bytes:" + string(digest[:])
		if index := item.Get("output_index"); index.Exists() {
			if index.Type != gjson.Number {
				return false
			}
			position, err := strconv.ParseUint(index.Raw, 10, 63)
			if err != nil {
				return false
			}
			key = "index:" + strconv.FormatUint(position, 10)
		}
		if previous, exists := p.seenImageFrames[key]; exists {
			return previous == digest
		}
		if p.seenImageFrames == nil {
			p.seenImageFrames = make(map[string][32]byte)
		}
		p.seenImageFrames[key] = digest
	}
	// The signed usage contract accepts at most 512 images.
	if len(p.images) >= 512 || (p.imageLimit > 0 && len(p.images) >= p.imageLimit) {
		return false
	}
	_, size, err := responsescompat.ReturnedImageFormat(pixels.Str)
	if err != nil {
		return false
	}
	quality := item.Get("quality")
	if !quality.Exists() {
		quality = root.Get("quality")
	}
	var observedQuality string
	if quality.Exists() && quality.Type != gjson.Null {
		if quality.Type != gjson.String || len(quality.Str) > 16 {
			return false
		}
		observedQuality = quality.Str
	}
	p.images = append(p.images, DeliveredImage{Size: size, Quality: observedQuality})
	return true
}
