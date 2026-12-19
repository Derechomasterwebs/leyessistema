package push

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Derechomasterwebs/leyessistema/internal/db"
)

// Service manages Web Push (RFC 8292 VAPID) subscriptions and per-law alerts.
// Uses empty-payload VAPID tickles so it requires zero external crypto deps;
// the Service Worker fetches fresh change details when woken.
type Service struct {
	db      *db.DB
	subject string
	client  *http.Client

	mu      sync.Mutex
	privKey *ecdsa.PrivateKey
	pubB64  string
}

func NewService(database *db.DB, siteURL string) *Service {
	subj := strings.TrimSpace(siteURL)
	if !strings.HasPrefix(subj, "http") && !strings.HasPrefix(subj, "mailto:") {
		subj = "https://bcloud.es.eu.org"
	}
	return &Service{
		db:      database,
		subject: subj,
		client:  &http.Client{Timeout: 12 * time.Second},
	}
}

// PublicKey returns the URL-safe base64 uncompressed P-256 VAPID public key,
// generating and persisting a keypair in app_config on first use.
func (s *Service) PublicKey(ctx context.Context) (string, error) {
	if err := s.ensureKeys(ctx); err != nil {
		return "", err
	}
	return s.pubB64, nil
}

func (s *Service) ensureKeys(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.privKey != nil && s.pubB64 != "" {
		return nil
	}

	privB64 := s.db.GetConfig(ctx, "vapid_priv_der", "")
	pubB64 := s.db.GetConfig(ctx, "vapid_pub_raw", "")
	if privB64 != "" && pubB64 != "" {
		if der, err := base64.RawURLEncoding.DecodeString(privB64); err == nil {
			if pk, err := x509.ParseECPrivateKey(der); err == nil {
				s.privKey = pk
				s.pubB64 = pubB64
				return nil
			}
		}
	}

	pk, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return fmt.Errorf("generate vapid key: %w", err)
	}
	der, err := x509.MarshalECPrivateKey(pk)
	if err != nil {
		return err
	}
	uncomp := make([]byte, 65)
	uncomp[0] = 0x04
	pk.PublicKey.X.FillBytes(uncomp[1:33])
	pk.PublicKey.Y.FillBytes(uncomp[33:65])

	privEnc := base64.RawURLEncoding.EncodeToString(der)
	pubEnc := base64.RawURLEncoding.EncodeToString(uncomp)
	if err := s.db.SetConfig(ctx, "vapid_priv_der", privEnc); err != nil {
		return err
	}
	if err := s.db.SetConfig(ctx, "vapid_pub_raw", pubEnc); err != nil {
		return err
	}
	s.privKey = pk
	s.pubB64 = pubEnc
	return nil
}

// SubscribeLaw saves the browser subscription and links it to idBoe.
func (s *Service) SubscribeLaw(ctx context.Context, endpoint, p256dh, auth, idBoe string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	return s.db.WithWriteLock(func() error {
		if _, err := s.db.SQL().ExecContext(ctx,
			`INSERT INTO push_subscriptions(endpoint, p256dh, auth, created_at) VALUES(?,?,?,?)
			 ON CONFLICT(endpoint) DO UPDATE SET p256dh=excluded.p256dh, auth=excluded.auth`,
			endpoint, p256dh, auth, now,
		); err != nil {
			return err
		}
		_, err := s.db.SQL().ExecContext(ctx,
			`INSERT OR IGNORE INTO push_law_follows(endpoint, id_boe, created_at) VALUES(?,?,?)`,
			endpoint, strings.ToUpper(idBoe), now,
		)
		return err
	})
}

// UnsubscribeLaw removes the link between endpoint and idBoe.
func (s *Service) UnsubscribeLaw(ctx context.Context, endpoint, idBoe string) error {
	return s.db.WithWriteLock(func() error {
		_, err := s.db.SQL().ExecContext(ctx,
			`DELETE FROM push_law_follows WHERE endpoint=? AND id_boe=?`,
			endpoint, strings.ToUpper(idBoe),
		)
		return err
	})
}

// IsFollowing reports whether endpoint currently follows idBoe.
func (s *Service) IsFollowing(ctx context.Context, endpoint, idBoe string) bool {
	if endpoint == "" || idBoe == "" {
		return false
	}
	var cnt int
	_ = s.db.SQL().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM push_law_follows WHERE endpoint=? AND id_boe=?`,
		endpoint, strings.ToUpper(idBoe),
	).Scan(&cnt)
	return cnt > 0
}

// NotifyLaw sends a VAPID-signed push tickle to every subscriber following idBoe.
// Expired endpoints (404/410) are pruned automatically.
func (s *Service) NotifyLaw(ctx context.Context, idBoe string) int {
	if err := s.ensureKeys(ctx); err != nil {
		return 0
	}
	rows, err := s.db.SQL().QueryContext(ctx,
		`SELECT endpoint FROM push_law_follows WHERE id_boe=?`, strings.ToUpper(idBoe))
	if err != nil {
		return 0
	}
	var endpoints []string
	for rows.Next() {
		var ep string
		if rows.Scan(&ep) == nil && ep != "" {
			endpoints = append(endpoints, ep)
		}
	}
	_ = rows.Close()

	sent := 0
	for _, ep := range endpoints {
		u, err := url.Parse(ep)
		if err != nil || u.Host == "" {
			continue
		}
		aud := u.Scheme + "://" + u.Host
		jwt, err := s.signVAPIDJWT(aud)
		if err != nil {
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep, nil)
		if err != nil {
			continue
		}
		req.Header.Set("TTL", "86400")
		req.Header.Set("Urgency", "normal")
		req.Header.Set("Authorization", fmt.Sprintf("vapid t=%s, k=%s", jwt, s.pubB64))
		resp, err := s.client.Do(req)
		if err != nil {
			continue
		}
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
			_ = s.db.WithWriteLock(func() error {
				_, err := s.db.SQL().ExecContext(ctx, `DELETE FROM push_subscriptions WHERE endpoint=?`, ep)
				return err
			})
			continue
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			sent++
		}
	}
	return sent
}

func (s *Service) signVAPIDJWT(aud string) (string, error) {
	hdr, _ := json.Marshal(map[string]string{"typ": "JWT", "alg": "ES256"})
	claims, _ := json.Marshal(map[string]any{
		"aud": aud,
		"exp": time.Now().UTC().Add(12 * time.Hour).Unix(),
		"sub": s.subject,
	})
	signingInput := base64.RawURLEncoding.EncodeToString(hdr) + "." + base64.RawURLEncoding.EncodeToString(claims)
	hash := sha256.Sum256([]byte(signingInput))

	s.mu.Lock()
	pk := s.privKey
	s.mu.Unlock()
	r, sigS, err := ecdsa.Sign(rand.Reader, pk, hash[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	sigS.FillBytes(sig[32:64])
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}
