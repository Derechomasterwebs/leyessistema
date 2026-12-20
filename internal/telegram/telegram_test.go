package telegram

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"
)

func signTestPayload(p LoginPayload, token string) string {
	fields := map[string]string{
		"id":         fmt.Sprintf("%d", p.ID),
		"auth_date":  fmt.Sprintf("%d", p.AuthDate),
		"first_name": p.FirstName,
	}
	if p.LastName != "" {
		fields["last_name"] = p.LastName
	}
	if p.Username != "" {
		fields["username"] = p.Username
	}
	if p.PhotoURL != "" {
		fields["photo_url"] = p.PhotoURL
	}
	var keys []string
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var lines []string
	for _, k := range keys {
		lines = append(lines, k+"="+fields[k])
	}
	secret := sha256.Sum256([]byte(token))
	mac := hmac.New(sha256.New, secret[:])
	mac.Write([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(mac.Sum(nil))
}

func TestVerifyLoginPayload(t *testing.T) {
	token := "123456:TEST_BOT_TOKEN"
	now := time.Unix(1700000100, 0)
	p := LoginPayload{
		ID:        987654321,
		FirstName: "Manuel",
		LastName:  "Bernal",
		Username:  "manuelbc",
		AuthDate:  now.Unix() - 30,
	}
	p.Hash = signTestPayload(p, token)

	if err := VerifyLoginPayload(p, token, now); err != nil {
		t.Fatalf("expected valid payload, got error: %v", err)
	}

	// Tampered ID must fail
	bad := p
	bad.ID = 111111
	if err := VerifyLoginPayload(bad, token, now); err == nil {
		t.Fatalf("expected tampered payload to fail")
	}

	// Expired auth_date must fail
	expired := p
	expired.AuthDate = now.Unix() - 90000
	expired.Hash = signTestPayload(expired, token)
	if err := VerifyLoginPayload(expired, token, now); err == nil {
		t.Fatalf("expected expired payload to fail")
	}
}
