// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package directory

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const (
	// maxEnvelope is the largest list that is read: what the directory may
	// publish at most (its docs/lists.md, "Size limit").
	maxEnvelope   = 8_000_000
	maxSignatures = 8
	clockSkew     = 5 * time.Minute
	// tooOld is how long after its issue a list may still be shown.
	tooOld = 90 * 24 * time.Hour
)

var (
	// errSignature: no trusted key signed these bytes.
	errSignature = errors.New("no valid signature from a trusted key")
	// errSerial: a list older than, or contradicting, the one accepted last.
	errSerial = errors.New("the serial is not higher than the last accepted one")
)

// keyring maps a kid to its public key.
type keyring map[string]ed25519.PublicKey

// signed is an envelope whose signature verified.
type signed struct {
	envelope []byte
	payload  []byte
	serial   int64
	issued   time.Time
	expires  time.Time
}

// verify checks an envelope against the trusted keys, and only then reads the
// payload. list is the name the payload has to give itself.
func verify(envelope []byte, trusted keyring, list string, now time.Time) (*signed, error) {
	if len(envelope) > maxEnvelope {
		return nil, errors.New("the list is too large")
	}
	var env struct {
		Payload    string `json:"payload"`
		Signatures []struct {
			KID string `json:"kid"`
			Alg string `json:"alg"`
			Sig string `json:"sig"`
		} `json:"signatures"`
	}
	if err := json.Unmarshal(envelope, &env); err != nil {
		return nil, errors.New("the list is not a signed envelope")
	}
	if n := len(env.Signatures); n == 0 || n > maxSignatures {
		return nil, errors.New("the list has a wrong number of signatures")
	}
	payload, err := base64.RawURLEncoding.DecodeString(env.Payload)
	if err != nil {
		return nil, errors.New("the payload is not base64url")
	}
	valid := false
	for _, s := range env.Signatures {
		key, ok := trusted[s.KID]
		if !ok || s.Alg != "Ed25519" {
			continue // an unknown or revoked key: another signature may still be valid
		}
		sig, err := base64.RawURLEncoding.DecodeString(s.Sig)
		if err == nil && len(key) == ed25519.PublicKeySize && ed25519.Verify(key, payload, sig) {
			valid = true
			break
		}
	}
	if !valid {
		return nil, errSignature
	}

	var head struct {
		List    string `json:"list"`
		Version int    `json:"version"`
		Serial  int64  `json:"serial"`
		Issued  string `json:"issued_at"`
		Expires string `json:"expires_at"`
	}
	if err := json.Unmarshal(payload, &head); err != nil {
		return nil, fmt.Errorf("the payload cannot be read: %w", err)
	}
	if head.List != list {
		return nil, fmt.Errorf("this is not the list %q", list)
	}
	if head.Version != 1 {
		return nil, errors.New("unsupported list version")
	}
	if head.Serial < 1 {
		return nil, errors.New("the list has no serial")
	}
	s := &signed{envelope: envelope, payload: payload, serial: head.Serial}
	if s.issued, err = time.Parse(time.RFC3339, head.Issued); err != nil {
		return nil, errors.New("the list has an invalid timestamp")
	}
	if s.expires, err = time.Parse(time.RFC3339, head.Expires); err != nil {
		return nil, errors.New("the list has an invalid timestamp")
	}
	if s.issued.After(now.Add(clockSkew)) {
		return nil, errors.New("the list was issued in the future")
	}
	return s, nil
}

// follows refuses a list that is not newer than the one accepted last: an old
// one could still have a server that was removed since. The same payload again
// is no replay, it is what the directory still publishes.
func (s *signed) follows(last *signed) error {
	if last == nil || s.serial > last.serial || s.serial == last.serial && bytes.Equal(s.payload, last.payload) {
		return nil
	}
	return errSerial
}

func (s *signed) tooOld(now time.Time) bool { return s.issued.Add(tooOld).Before(now) }

// listKeys are the keys of a verified key set that may sign lists now: active,
// and not past their not_after. There may be none, when all were revoked.
func (s *signed) listKeys(now time.Time) (keyring, error) {
	var set struct {
		Keys []struct {
			KID       string  `json:"kid"`
			Alg       string  `json:"alg"`
			PublicKey string  `json:"public_key"`
			Status    string  `json:"status"`
			NotAfter  *string `json:"not_after"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(s.payload, &set); err != nil || set.Keys == nil {
		return nil, errors.New("the key set cannot be read")
	}
	keys := keyring{}
	for _, k := range set.Keys {
		if k.Alg != "Ed25519" || k.Status != "active" {
			continue
		}
		if k.NotAfter != nil {
			if t, err := time.Parse(time.RFC3339, *k.NotAfter); err != nil || t.Before(now) {
				continue
			}
		}
		key, err := publicKey(k.PublicKey)
		if err != nil {
			return nil, err
		}
		keys[k.KID] = key
	}
	return keys, nil
}

// publicKey reads base64url of 32 raw bytes.
func publicKey(s string) (ed25519.PublicKey, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("a public key is not valid")
	}
	return ed25519.PublicKey(b), nil
}
