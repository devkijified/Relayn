package sign

// HMAC-SHA256 command signatures, same canonical JSON the cloud
// uses (sorted keys, no whitespace) and the existing Host verifies
// for desk-end / view-end / files-fetch.

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
)

func CanonicalJSON(v any) ([]byte, error) {
	switch t := v.(type) {
	case nil:
		return []byte("null"), nil
	case bool:
		if t {
			return []byte("true"), nil
		}
		return []byte("false"), nil
	case string:
		b, err := json.Marshal(t)
		return b, err
	case json.Number:
		return []byte(t.String()), nil
	case float64:
		b, err := json.Marshal(t)
		return b, err
	case []any:
		var buf bytes.Buffer
		buf.WriteByte('[')
		for i, item := range t {
			if i > 0 {
				buf.WriteByte(',')
			}
			part, err := CanonicalJSON(item)
			if err != nil {
				return nil, err
			}
			buf.Write(part)
		}
		buf.WriteByte(']')
		return buf.Bytes(), nil
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var buf bytes.Buffer
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			kb, err := json.Marshal(k)
			if err != nil {
				return nil, err
			}
			part, err := CanonicalJSON(t[k])
			if err != nil {
				return nil, err
			}
			buf.Write(kb)
			buf.WriteByte(':')
			buf.Write(part)
		}
		buf.WriteByte('}')
		return buf.Bytes(), nil
	default:
		raw, err := json.Marshal(t)
		if err != nil {
			return nil, err
		}
		var decoded any
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&decoded); err != nil {
			return nil, err
		}
		return CanonicalJSON(decoded)
	}
}

func CommandMAC(secret, id, typ string, payload any) (string, error) {
	canon, err := CanonicalJSON(map[string]any{
		"id":      id,
		"type":    typ,
		"payload": payload,
	})
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(canon)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func Verify(secret, id, typ, signature string, payload any) bool {
	if secret == "" || signature == "" {
		return false
	}
	want, err := CommandMAC(secret, id, typ, payload)
	if err != nil {
		return false
	}
	return hmac.Equal([]byte(want), []byte(signature))
}

func MustMAC(secret, id, typ string, payload any) string {
	s, err := CommandMAC(secret, id, typ, payload)
	if err != nil {
		panic(fmt.Sprintf("sign: %v", err))
	}
	return s
}
