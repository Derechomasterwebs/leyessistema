package boe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	APIListaURL       = "https://www.boe.es/datosabiertos/api/legislacion-consolidada"
	APIIDBaseURL      = "https://www.boe.es/datosabiertos/api/legislacion-consolidada/id"
	APISumarioBaseURL = "https://www.boe.es/datosabiertos/api/boe/sumario"
	DiarioXMLBaseURL  = "https://www.boe.es/diario_boe/xml.php?id="
	UserAgent         = "Leyesserver/2.0 (+https://bcloud.es.eu.org)"
)

// ErrNotFound is returned when the BOE API responds with HTTP 404 (e.g. a day without a published bulletin).
var ErrNotFound = errors.New("boe resource not found (404)")

// CatalogItem is a normalized item returned by the BOE global catalog API.
type CatalogItem struct {
	IDBOE                 string `json:"idBoe"`
	Titulo                string `json:"titulo"`
	Rango                 string `json:"rango"`
	Ambito                string `json:"ambito"`
	FechaDisposicion      string `json:"fechaDisposicion"`
	FechaPublicacion      string `json:"fechaPublicacion"`
	FechaActualizacionBOE string `json:"fechaActualizacionBoe"`
	EstatusDerogacion     string `json:"estatusDerogacion"`
	FechaDerogacion       string `json:"fechaDerogacion"`
	EstatusAnulacion      string `json:"estatusAnulacion"`
	FechaAnulacion        string `json:"fechaAnulacion"`
	FechaVigencia         string `json:"fechaVigencia"`
	VigenciaAgotada       string `json:"vigenciaAgotada"`
	URLELI                string `json:"urlEli"`
}

// Client is a pooled HTTP/2 client with a simple token-bucket rate limiter and
// jittered exponential backoff for the BOE Open Data API.
type Client struct {
	httpClient *http.Client
	limiter    *rateLimiter
}

// NewClient creates a BOE API client limited to rps requests per second.
func NewClient(rps float64) *Client {
	if rps <= 0 {
		rps = 4.0
	}
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 60 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &Client{
		httpClient: &http.Client{
			Transport: transport,
			Timeout:   60 * time.Second,
		},
		limiter: newRateLimiter(rps),
	}
}

func (c *Client) get(ctx context.Context, url, accept string, timeout time.Duration, retries int) ([]byte, error) {
	if retries <= 0 {
		retries = 3
	}
	var lastErr error
	for attempt := 0; attempt < retries; attempt++ {
		if err := c.limiter.wait(ctx); err != nil {
			return nil, err
		}
		reqCtx, cancel := context.WithTimeout(ctx, timeout)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
		if err != nil {
			cancel()
			return nil, err
		}
		req.Header.Set("User-Agent", UserAgent)
		req.Header.Set("Accept", accept)

		resp, err := c.httpClient.Do(req)
		if err != nil {
			cancel()
			lastErr = err
		} else {
			body, readErr := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			cancel()
			if readErr != nil {
				lastErr = readErr
			} else if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return body, nil
			} else if resp.StatusCode == http.StatusNotFound {
				return nil, fmt.Errorf("%w: %s", ErrNotFound, url)
			} else if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests {
				return nil, fmt.Errorf("boe http %d for %s", resp.StatusCode, url)
			} else {
				lastErr = fmt.Errorf("boe http %d for %s", resp.StatusCode, url)
			}
		}

		if attempt < retries-1 {
			backoff := time.Duration(1<<attempt) * 1200 * time.Millisecond
			jitter := time.Duration(rand.IntN(600)) * time.Millisecond
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff + jitter):
			}
		}
	}
	if lastErr == nil {
		lastErr = errors.New("boe request failed")
	}
	return nil, lastErr
}

// FetchCatalog downloads the full BOE consolidated legislation catalog.
func (c *Client) FetchCatalog(ctx context.Context) ([]CatalogItem, error) {
	body, err := c.get(ctx, APIListaURL+"?limit=-1", "application/json", 90*time.Second, 3)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decode catalog envelope: %w", err)
	}
	var rawList []map[string]any
	if err := json.Unmarshal(payload.Data, &rawList); err != nil {
		var nested map[string]json.RawMessage
		if err2 := json.Unmarshal(payload.Data, &nested); err2 == nil {
			for _, k := range []string{"lista", "normas", "items", "resultados"} {
				if raw, ok := nested[k]; ok {
					if err3 := json.Unmarshal(raw, &rawList); err3 == nil {
						break
					}
				}
			}
		}
		if len(rawList) == 0 {
			return nil, fmt.Errorf("decode catalog list: %w", err)
		}
	}

	items := make([]CatalogItem, 0, len(rawList))
	for _, m := range rawList {
		id := strings.ToUpper(strings.TrimSpace(firstString(m, "identificador", "id", "id_norma")))
		if !strings.HasPrefix(id, "BOE-") {
			continue
		}
		titulo := strings.Join(strings.Fields(firstString(m, "titulo")), " ")
		if titulo == "" {
			titulo = id
		}
		items = append(items, CatalogItem{
			IDBOE:                 id,
			Titulo:                titulo,
			Rango:                 extractNestedText(m["rango"]),
			Ambito:                extractNestedText(m["ambito"]),
			FechaDisposicion:      strVal(m["fecha_disposicion"]),
			FechaPublicacion:      strVal(m["fecha_publicacion"]),
			FechaActualizacionBOE: strVal(m["fecha_actualizacion"]),
			EstatusDerogacion:     strVal(m["estatus_derogacion"]),
			FechaDerogacion:       strVal(m["fecha_derogacion"]),
			EstatusAnulacion:      strVal(m["estatus_anulacion"]),
			FechaAnulacion:        strVal(m["fecha_anulacion"]),
			FechaVigencia:         strVal(m["fecha_vigencia"]),
			VigenciaAgotada:       strVal(m["vigencia_agotada"]),
			URLELI:                strVal(m["url_eli"]),
		})
	}
	return items, nil
}

// FetchTextoXML downloads the consolidated XML text for a norm.
func (c *Client) FetchTextoXML(ctx context.Context, idBoe string) ([]byte, error) {
	url := fmt.Sprintf("%s/%s/texto", APIIDBaseURL, idBoe)
	return c.get(ctx, url, "application/xml", 60*time.Second, 3)
}

// FetchMetadatosJSON downloads /id/{id}/metadatos for a norm.
func (c *Client) FetchMetadatosJSON(ctx context.Context, idBoe string) (map[string]any, error) {
	url := fmt.Sprintf("%s/%s/metadatos", APIIDBaseURL, idBoe)
	body, err := c.get(ctx, url, "application/json", 30*time.Second, 2)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	if payload.Data == nil {
		return map[string]any{}, nil
	}
	if nested, ok := payload.Data["metadatos"].(map[string]any); ok {
		return nested, nil
	}
	return payload.Data, nil
}

// FetchAnalisisJSON downloads /id/{id}/analisis for a norm.
func (c *Client) FetchAnalisisJSON(ctx context.Context, idBoe string) (map[string]any, error) {
	url := fmt.Sprintf("%s/%s/analisis", APIIDBaseURL, idBoe)
	body, err := c.get(ctx, url, "application/json", 30*time.Second, 2)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	if payload.Data == nil {
		return map[string]any{}, nil
	}
	if nested, ok := payload.Data["analisis"].(map[string]any); ok {
		return nested, nil
	}
	return payload.Data, nil
}

// SumarioItem is a lightweight entry extracted from a daily BOE sumario.
type SumarioItem struct {
	IDBOE        string `json:"idBoe"`
	Titulo       string `json:"titulo"`
	Departamento string `json:"departamento"`
	URLXML       string `json:"urlXml"`
	URLHTML      string `json:"urlHtml"`
}

// FetchSumario downloads and flattens all dispositions from the daily BOE sumario for date (YYYY-MM-DD or YYYYMMDD).
func (c *Client) FetchSumario(ctx context.Context, date string) ([]SumarioItem, error) {
	compact := strings.ReplaceAll(strings.TrimSpace(date), "-", "")
	if len(compact) != 8 {
		return nil, fmt.Errorf("invalid sumario date: %q", date)
	}
	url := fmt.Sprintf("%s/%s", APISumarioBaseURL, compact)
	body, err := c.get(ctx, url, "application/json", 30*time.Second, 2)
	if err != nil {
		return nil, err
	}
	var root any
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, fmt.Errorf("decode sumario %s: %w", compact, err)
	}
	seen := make(map[string]struct{})
	var items []SumarioItem
	collectSumarioItems(root, "", seen, &items)
	return items, nil
}

func collectSumarioItems(node any, dept string, seen map[string]struct{}, out *[]SumarioItem) {
	switch v := node.(type) {
	case []any:
		for _, el := range v {
			collectSumarioItems(el, dept, seen, out)
		}
	case map[string]any:
		curDept := dept
		if n := strVal(v["nombre"]); n != "" {
			if _, hasItem := v["epigrafe"]; hasItem {
				curDept = n
			} else if _, hasItem2 := v["item"]; hasItem2 {
				curDept = n
			}
		}
		if id := strings.ToUpper(strings.TrimSpace(strVal(v["identificador"]))); strings.HasPrefix(id, "BOE-A-") {
			if titulo := strings.Join(strings.Fields(strVal(v["titulo"])), " "); titulo != "" {
				if _, dup := seen[id]; !dup {
					seen[id] = struct{}{}
					*out = append(*out, SumarioItem{
						IDBOE:        id,
						Titulo:       titulo,
						Departamento: curDept,
						URLXML:       strVal(v["url_xml"]),
						URLHTML:      strVal(v["url_html"]),
					})
				}
			}
		}
		for _, child := range v {
			collectSumarioItems(child, curDept, seen, out)
		}
	}
}

// FetchDiarioXML downloads the official XML document for a diario_boe disposition ID (e.g. BOE-A-2026-23826).
func (c *Client) FetchDiarioXML(ctx context.Context, idBoe string) ([]byte, error) {
	id := strings.ToUpper(strings.TrimSpace(idBoe))
	if !isStrictBOEID(id) {
		return nil, fmt.Errorf("invalid boe id: %q", idBoe)
	}
	return c.get(ctx, DiarioXMLBaseURL+id, "application/xml", 45*time.Second, 3)
}

func isStrictBOEID(id string) bool {
	parts := strings.Split(id, "-")
	if len(parts) != 4 || parts[0] != "BOE" || len(parts[1]) != 1 || parts[1][0] < 'A' || parts[1][0] > 'Z' || len(parts[2]) != 4 || len(parts[3]) == 0 {
		return false
	}
	for _, ch := range parts[2] + parts[3] {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s := strVal(m[k]); s != "" {
			return s
		}
	}
	return ""
}

func extractNestedText(v any) string {
	if m, ok := v.(map[string]any); ok {
		if t := strVal(m["texto"]); t != "" {
			return t
		}
		return strVal(m["nombre"])
	}
	return strVal(v)
}

func strVal(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

// rateLimiter enforces a smooth minimum interval between outbound BOE requests.
type rateLimiter struct {
	mu       sync.Mutex
	interval time.Duration
	next     time.Time
}

func newRateLimiter(rps float64) *rateLimiter {
	iv := time.Duration(float64(time.Second) / rps)
	if iv < 50*time.Millisecond {
		iv = 50 * time.Millisecond
	}
	return &rateLimiter{interval: iv}
}

func (rl *rateLimiter) wait(ctx context.Context) error {
	rl.mu.Lock()
	now := time.Now()
	if rl.next.Before(now) {
		rl.next = now
	}
	waitUntil := rl.next
	rl.next = rl.next.Add(rl.interval)
	rl.mu.Unlock()

	d := time.Until(waitUntil)
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
