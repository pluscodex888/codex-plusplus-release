package errorregression

import "encoding/json"

// wireRedactor masks credential-valued JSON fields even when reads split a
// key, escape or value. It retains at most 256 bytes of a string token; large
// history/tool strings stream directly to the archive. HTTP headers and URL
// userinfo/query are never passed to the archive.
type wireRedactor struct {
	quoted, escaped, overflow, potential, hide, started bool
	token                                               []byte
	depth                                               int
}

func secretField(s string) bool {
	switch s {
	case "authorization", "Authorization", "proxy_authorization", "Proxy-Authorization", "api_key", "apiKey", "apikey", "access_token", "refresh_token", "id_token", "client_secret", "password", "secret", "cookie", "Cookie", "x-api-key":
		return true
	}
	return false
}
func (r *wireRedactor) feed(input []byte) []byte {
	out := make([]byte, 0, len(input))
	for _, b := range input {
		if r.hide {
			if !r.started {
				if b == ' ' || b == '\r' || b == '\n' || b == '\t' {
					continue
				}
				r.started = true
				if b == '"' {
					r.quoted = true
					continue
				}
				if b == '{' || b == '[' {
					r.depth = 1
					continue
				}
			}
			if r.quoted {
				if r.escaped {
					r.escaped = false
					continue
				}
				if b == '\\' {
					r.escaped = true
					continue
				}
				if b == '"' {
					r.quoted = false
					if r.depth == 0 {
						out = append(out, `"[REDACTED]"`...)
						r.hide = false
						r.started = false
					}
				}
				continue
			}
			if b == '"' {
				r.quoted = true
				continue
			}
			if b == '{' || b == '[' {
				r.depth++
				continue
			}
			if r.depth > 0 {
				if b == '}' || b == ']' {
					r.depth--
					if r.depth == 0 {
						out = append(out, `"[REDACTED]"`...)
						r.hide = false
						r.started = false
					}
				}
				continue
			}
			if b != ',' && b != '}' && b != ']' && b != ' ' && b != '\n' && b != '\r' && b != '\t' {
				continue
			}
			out = append(out, `"[REDACTED]"`...)
			r.hide = false
			r.started = false
		}
		if r.quoted {
			if r.overflow {
				out = append(out, b)
			} else {
				r.token = append(r.token, b)
				if len(r.token) > 256 {
					out = append(out, r.token...)
					r.token = nil
					r.overflow = true
				}
			}
			if r.escaped {
				r.escaped = false
				continue
			}
			if b == '\\' {
				r.escaped = true
				continue
			}
			if b == '"' {
				r.quoted = false
				r.potential = false
				if !r.overflow {
					out = append(out, r.token...)
					var key string
					if json.Unmarshal(r.token, &key) == nil {
						r.potential = secretField(key)
					}
				}
				r.token = nil
				r.overflow = false
			}
			continue
		}
		if b == '"' {
			r.quoted = true
			r.token = []byte{'"'}
			r.potential = false
			continue
		}
		out = append(out, b)
		if b == ':' && r.potential {
			r.hide = true
			r.started = false
			r.potential = false
			continue
		}
		if b != ' ' && b != '\n' && b != '\r' && b != '\t' {
			r.potential = false
		}
	}
	return out
}
func (r *wireRedactor) finish() []byte {
	if r.hide {
		r.hide = false
		r.token = nil
		return []byte(`"[REDACTED]"`)
	}
	result := r.token
	r.token = nil
	return result
}
