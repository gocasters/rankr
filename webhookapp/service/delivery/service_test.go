package delivery

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

const (
	testHookID      = "12345"
	testEventName   = "push"
	testDeliveryUID = "delivery-123"
)

func TestVerifyEventAcceptsValidGitHubSignature(t *testing.T) {
	secret := []byte("test-secret")
	payload := []byte(`{"ref":"refs/heads/main"}`)
	service := New(nil, nil, nil, secret, 1<<20, "", 0)

	got, err := service.VerifyEvent(strings.NewReader(string(payload)), testHookID, testEventName, testDeliveryUID, signPayload(secret, payload))
	if err != nil {
		t.Fatalf("VerifyEvent() error = %v", err)
	}
	if string(got) != string(payload) {
		t.Fatalf("VerifyEvent() payload = %q, want %q", got, payload)
	}
}

func TestVerifyEventRejectsMissingGitHubHeaders(t *testing.T) {
	secret := []byte("test-secret")
	payload := []byte(`{"action":"opened"}`)
	signature := signPayload(secret, payload)

	tests := []struct {
		name        string
		hookID      string
		eventName   string
		deliveryUID string
		signature   string
		wantError   string
	}{
		{name: "hook ID", eventName: testEventName, deliveryUID: testDeliveryUID, signature: signature, wantError: "X-GitHub-Hook-ID"},
		{name: "event name", hookID: testHookID, deliveryUID: testDeliveryUID, signature: signature, wantError: "X-GitHub-Event"},
		{name: "delivery ID", hookID: testHookID, eventName: testEventName, signature: signature, wantError: "X-GitHub-Delivery"},
		{name: "signature", hookID: testHookID, eventName: testEventName, deliveryUID: testDeliveryUID, wantError: "X-Hub-Signature-256"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := New(nil, nil, nil, secret, 1<<20, "", 0)
			_, err := service.VerifyEvent(strings.NewReader(string(payload)), tt.hookID, tt.eventName, tt.deliveryUID, tt.signature)
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("VerifyEvent() error = %v, want error containing %q", err, tt.wantError)
			}
		})
	}
}

func TestVerifyEventRejectsMalformedGitHubSignature(t *testing.T) {
	service := New(nil, nil, nil, []byte("test-secret"), 1<<20, "", 0)

	for _, signature := range []string{"deadbeef", "sha256=not-hex"} {
		t.Run(signature, func(t *testing.T) {
			_, err := service.VerifyEvent(strings.NewReader(`{}`), testHookID, testEventName, testDeliveryUID, signature)
			if err == nil {
				t.Fatal("VerifyEvent() error = nil, want malformed signature error")
			}
		})
	}
}

func TestVerifyEventRejectsIncorrectGitHubSignature(t *testing.T) {
	secret := []byte("test-secret")
	service := New(nil, nil, nil, secret, 1<<20, "", 0)
	signature := signPayload(secret, []byte(`{"action":"closed"}`))

	_, err := service.VerifyEvent(strings.NewReader(`{"action":"opened"}`), testHookID, testEventName, testDeliveryUID, signature)
	if err == nil || !strings.Contains(err.Error(), "verification failed") {
		t.Fatalf("VerifyEvent() error = %v, want verification failure", err)
	}
}

func TestVerifyEventRejectsEmptySecret(t *testing.T) {
	payload := []byte(`{"action":"opened"}`)
	service := New(nil, nil, nil, nil, 1<<20, "", 0)

	_, err := service.VerifyEvent(strings.NewReader(string(payload)), testHookID, testEventName, testDeliveryUID, signPayload(nil, payload))
	if !errors.Is(err, ErrWebhookConfig) || errors.Is(err, ErrWebhookHmacSigFailure) {
		t.Fatalf("VerifyEvent() error = %v, want ErrWebhookConfig and not ErrWebhookHmacSigFailure", err)
	}
}

func TestVerifyEventRejectsPayloadOverLimit(t *testing.T) {
	secret := []byte("test-secret")
	payload := []byte("12345")
	service := New(nil, nil, nil, secret, 4, "", 0)

	// Signing the truncated prefix proves an oversized body cannot be accepted
	// merely because io.LimitReader silently stopped at the configured limit.
	_, err := service.VerifyEvent(strings.NewReader(string(payload)), testHookID, testEventName, testDeliveryUID, signPayload(secret, payload[:4]))
	if err == nil || !strings.Contains(err.Error(), "payload") {
		t.Fatalf("VerifyEvent() error = %v, want payload limit error", err)
	}
}

func TestVerifyEventReturnsSignatureFailureBeforeOtherChecks(t *testing.T) {
	secret := []byte("test-secret")
	tests := []struct {
		name        string
		hookID      string
		signature   string
		payload     string
		maxSize     int64
		wantSigFail bool
	}{
		{name: "hook ID and signature missing", payload: `{}`, maxSize: 1 << 20, wantSigFail: true},
		{name: "oversized body with missing signature", hookID: testHookID, payload: "12345", maxSize: 4, wantSigFail: true},
		{name: "oversized body with malformed signature", hookID: testHookID, signature: "deadbeef", payload: "12345", maxSize: 4, wantSigFail: true},
		{name: "hook ID missing with valid signature", signature: signPayload(secret, []byte(`{}`)), payload: `{}`, maxSize: 1 << 20},
		{name: "oversized body with well-formed signature", hookID: testHookID, signature: signPayload(secret, []byte("1234")), payload: "12345", maxSize: 4},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := New(nil, nil, nil, secret, tt.maxSize, "", 0)
			_, err := service.VerifyEvent(strings.NewReader(tt.payload), tt.hookID, testEventName, testDeliveryUID, tt.signature)
			if err == nil {
				t.Fatal("VerifyEvent() error = nil, want error")
			}
			if got := errors.Is(err, ErrWebhookHmacSigFailure); got != tt.wantSigFail {
				t.Fatalf("VerifyEvent() error = %v, ErrWebhookHmacSigFailure = %t, want %t", err, got, tt.wantSigFail)
			}
		})
	}
}

func signPayload(secret, payload []byte) string {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(payload)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// sigMatches independently decides whether the header is a valid signature.
func sigMatches(secret, payload []byte, header string) bool {
	raw, ok := strings.CutPrefix(header, "sha256=")
	if !ok {
		return false
	}
	got, err := hex.DecodeString(raw)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(payload)
	return hmac.Equal(got, mac.Sum(nil))
}

func FuzzVerifyEvent(f *testing.F) {
	secret := []byte("rankr-webhook-test-secret")
	const maxEventSize int64 = 4096

	valid := []byte(`{"action":"opened","number":1}`)
	atMax := bytes.Repeat([]byte("a"), int(maxEventSize))
	overMax := bytes.Repeat([]byte("a"), int(maxEventSize)+1)

	// sign=true: fuzzer reaches the success path with arbitrary payloads.
	f.Add(valid, "12345", "pull_request", "delivery-uid-1", "", true)
	f.Add([]byte{}, "12345", "ping", "delivery-uid-2", "", true)
	f.Add(atMax, "12345", "push", "delivery-uid-3", "", true)
	f.Add(overMax, "12345", "push", "delivery-uid-4", "", true)

	// sign=false: malformed / wrong signatures.
	for _, sig := range []string{
		"", "sha256=", "sha256=0000", "sha1=abcdef", "sha256=zz",
		"sha256=" + strings.Repeat("0", 64),
		strings.ToUpper(signPayload(secret, valid)),
		signPayload([]byte("other-secret"), valid),
	} {
		f.Add(valid, "12345", "pull_request", "delivery-uid-5", sig, false)
	}
	f.Add(valid, "", "", "", signPayload(secret, valid), false)

	svc := &Service{githubHmacSecret: secret, githubMaxEventSize: maxEventSize}

	f.Fuzz(func(t *testing.T, payload []byte, hookID, eventName, deliveryUID, hubSig256 string, sign bool) {
		if sign {
			hubSig256 = signPayload(secret, payload)
		}

		event, err := svc.VerifyEvent(bytes.NewReader(payload), hookID, eventName, deliveryUID, hubSig256)
		if err != nil {
			if len(event) != 0 {
				t.Fatalf("expected empty event on error, got %d bytes", len(event))
			}
			return
		}

		if !sigMatches(secret, payload, hubSig256) {
			t.Fatalf("accepted an invalid signature %q", hubSig256)
		}
		if int64(len(event)) > svc.githubMaxEventSize {
			t.Fatalf("event length %d exceeded max size %d", len(event), svc.githubMaxEventSize)
		}
		if !bytes.Equal(event, payload) {
			t.Fatalf("verified event mismatch: got %q, want %q", event, payload)
		}
	})
}
