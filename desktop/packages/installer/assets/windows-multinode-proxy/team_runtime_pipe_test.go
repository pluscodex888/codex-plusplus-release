package main

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

func teamRuntimeTestLimits() teamRuntimePipeLimits {
	return teamRuntimePipeLimits{MessageBytes: 64 * 1024, TotalBytes: 1024 * 1024, Processes: 4, JobMemoryBytes: 256 * 1024 * 1024}
}

type teamRuntimeChunkReader struct {
	data  []byte
	chunk int
}

func (r *teamRuntimeChunkReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	if len(p) > r.chunk {
		p = p[:r.chunk]
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

func TestTeamRuntimePipeFraming(t *testing.T) {
	first := []byte(` {"id":1,"result":{"x":1.25,"y":1e-3,"text":"\ud83d\ude00"}} `)
	second := []byte(`{"method":"event","params":{"value":"` + strings.Repeat("x", 20000) + `"}}`)
	wire := append(append(append(append([]byte{}, first...), 0), second...), 0)
	for _, chunk := range []int{1, 3, 16384, len(wire)} {
		t.Run(string(rune('A'+chunk%26)), func(t *testing.T) {
			var output bytes.Buffer
			stopped := 0
			codec, err := newTeamRuntimePipeCodec(&teamRuntimeChunkReader{wire, chunk}, &output, teamRuntimeTestLimits(), func() { stopped++ })
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range [][]byte{first, second} {
				got, err := codec.ReadMessage()
				if err != nil || !bytes.Equal(got, want) {
					t.Fatalf("message changed: err=%v length=%d", err, len(got))
				}
				if err := codec.WriteMessage(got); err != nil {
					t.Fatal(err)
				}
			}
			if !bytes.Equal(output.Bytes(), wire) || stopped != 0 {
				t.Fatal("framing or lifecycle changed")
			}
			if _, err := codec.ReadMessage(); !errors.Is(err, io.EOF) {
				t.Fatalf("EOF: %v", err)
			}
			if stopped != 1 {
				t.Fatal("EOF did not stop transport")
			}
		})
	}
}

func TestTeamRuntimePipeRejectsMalformed(t *testing.T) {
	cases := map[string][]byte{
		"duplicate":        []byte(`{"id":1,"\u0069d":2}`),
		"nested_duplicate": []byte(`{"x":{"a":1,"a":2}}`),
		"null":             []byte(`null`), "array": []byte(`[]`), "empty": {},
		"bom":            append([]byte{0xef, 0xbb, 0xbf}, []byte(`{}`)...),
		"invalid_utf8":   {'{', '"', 'x', '"', ':', '"', 0xff, '"', '}'},
		"high_surrogate": []byte(`{"x":"\ud800"}`),
		"low_surrogate":  []byte(`{"x":"\udfff"}`),
		"trailing":       []byte(`{} {}`), "literal_nul": []byte("{\"x\":\"a\x00b\"}"),
		"depth": []byte(`{"x":` + strings.Repeat("[", 65) + "0" + strings.Repeat("]", 65) + "}"),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			for _, read := range []bool{false, true} {
				var output bytes.Buffer
				stopped := 0
				codec, err := newTeamRuntimePipeCodec(bytes.NewReader(append(append([]byte{}, raw...), 0)), &output, teamRuntimeTestLimits(), func() { stopped++ })
				if err != nil {
					t.Fatal(err)
				}
				if read {
					_, err = codec.ReadMessage()
				} else {
					err = codec.WriteMessage(raw)
				}
				if err == nil {
					t.Fatal("malformed message accepted")
				}
				if err = codec.WriteMessage([]byte(`{}`)); err == nil {
					t.Fatal("terminal stream reused")
				}
				if _, err = codec.ReadMessage(); err == nil {
					t.Fatal("terminal stream resynchronized")
				}
				if stopped != 1 || output.Len() != 0 {
					t.Fatal("terminal failure emitted output or stopped repeatedly")
				}
			}
		})
	}
}

func TestTeamRuntimePipeBudgetsAndTruncation(t *testing.T) {
	t.Run("truncated", func(t *testing.T) {
		codec, _ := newTeamRuntimePipeCodec(strings.NewReader(`{"id":1}`), io.Discard, teamRuntimeTestLimits(), func() {})
		if _, err := codec.ReadMessage(); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("%v", err)
		}
	})
	for _, read := range []bool{false, true} {
		limits := teamRuntimeTestLimits()
		limits.MessageBytes = 2
		limits.TotalBytes = 6
		codec, _ := newTeamRuntimePipeCodec(strings.NewReader("{}\x00{}\x00"), io.Discard, limits, func() {})
		if err := codec.WriteMessage([]byte(`{}`)); err != nil {
			t.Fatal(err)
		}
		if _, err := codec.ReadMessage(); err != nil {
			t.Fatal(err)
		}
		var err error
		if read {
			_, err = codec.ReadMessage()
		} else {
			err = codec.WriteMessage([]byte(`{}`))
		}
		if !errors.Is(err, errTeamRuntimePipeBudget) {
			t.Fatalf("aggregate read=%v: %v", read, err)
		}
		codec, _ = newTeamRuntimePipeCodec(strings.NewReader("{ }\x00"), io.Discard, limits, func() {})
		if read {
			_, err = codec.ReadMessage()
		} else {
			err = codec.WriteMessage([]byte(`{ }`))
		}
		if !errors.Is(err, errTeamRuntimePipeBudget) {
			t.Fatalf("frame read=%v: %v", read, err)
		}
	}
}

type teamRuntimeShortWriter struct {
	bytes.Buffer
	zero    bool
	failure error
}

func (w *teamRuntimeShortWriter) Write(b []byte) (int, error) {
	if w.zero {
		return 0, nil
	}
	if w.failure != nil {
		return 0, w.failure
	}
	return w.Buffer.Write(b[:1])
}
func TestTeamRuntimePipePartialWrites(t *testing.T) {
	for _, kind := range []string{"partial", "zero", "error"} {
		t.Run(kind, func(t *testing.T) {
			writer := &teamRuntimeShortWriter{zero: kind == "zero"}
			if kind == "error" {
				writer.failure = io.ErrClosedPipe
			}
			stopped := 0
			codec, _ := newTeamRuntimePipeCodec(strings.NewReader(""), writer, teamRuntimeTestLimits(), func() { stopped++ })
			err := codec.WriteMessage([]byte(`{"id":1}`))
			if kind == "partial" {
				if err != nil || writer.String() != "{\"id\":1}\x00" {
					t.Fatal("partial writes changed bytes", err)
				}
			} else if err == nil || stopped != 1 {
				t.Fatal("write failure not terminal")
			}
		})
	}
}

func TestTeamRuntimePipeInvalidLimits(t *testing.T) {
	base := teamRuntimeTestLimits()
	cases := []teamRuntimePipeLimits{{}, base, base, base, base, base, base}
	cases[1].MessageBytes = 96*1024*1024 + 1
	cases[2].TotalBytes = int64(base.MessageBytes)
	cases[3].TotalBytes = 512*1024*1024 + 1
	cases[4].Processes = 65
	cases[5].JobMemoryBytes = 31 * 1024 * 1024
	cases[6].JobMemoryBytes = 2*1024*1024*1024 + 1
	for _, limits := range cases {
		if _, err := newTeamRuntimePipeCodec(strings.NewReader(""), io.Discard, limits, func() {}); err == nil {
			t.Fatal("invalid budget accepted")
		}
	}
}
