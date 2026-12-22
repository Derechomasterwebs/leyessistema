package pdf

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	StatusQueued    = "queued"
	StatusLoading   = "loading"
	StatusRendering = "rendering"
	StatusReady     = "ready"
	StatusError     = "error"

	defaultWorkers  = 2
	defaultQueueCap = 48
	jobRetention    = 30 * time.Minute
	renderTimeout   = 4 * time.Minute
)

// JobSnapshot is the JSON-serializable state of a queued PDF generation job.
type JobSnapshot struct {
	ID             string `json:"id"`
	IDBOE          string `json:"idBoe"`
	Fecha          string `json:"fecha,omitempty"`
	Filename       string `json:"filename"`
	Status         string `json:"status"` // queued | loading | rendering | ready | error
	Progress       int    `json:"progress"`
	Phase          string `json:"phase"`
	Cached         bool   `json:"cached"`
	Error          string `json:"error,omitempty"`
	TelegramQueued bool   `json:"telegramQueued,omitempty"`
	TelegramSent   bool   `json:"telegramSent,omitempty"`
	TelegramError  string `json:"telegramError,omitempty"`
	FileSize       int64  `json:"fileSize,omitempty"`
	CreatedAt      string `json:"createdAt"`
	UpdatedAt      string `json:"updatedAt"`
}

// JobBuilder returns the HTML bytes to render and the download filename.
type JobBuilder func(ctx context.Context) (htmlDoc []byte, filename string, err error)

// TelegramSender sends a finished PDF file to a Telegram user chat ID.
type TelegramSender func(ctx context.Context, chatID int64, filename, filePath, caption string) error

type jobEntry struct {
	mu           sync.Mutex
	id           string
	cacheKey     string
	idBoe        string
	fecha        string
	title        string
	filename     string
	filePath     string
	fileSize     int64
	status       string
	progress     int
	phase        string
	cached       bool
	errMsg       string
	tgTargets    map[int64]bool
	tgSent       map[int64]bool
	tgErrors     map[int64]string
	createdAt    time.Time
	updatedAt    time.Time
	builder      JobBuilder
	estimatedSec float64
}

func (j *jobEntry) snapshot(forChatID int64) JobSnapshot {
	j.mu.Lock()
	defer j.mu.Unlock()
	s := JobSnapshot{
		ID:        j.id,
		IDBOE:     j.idBoe,
		Fecha:     j.fecha,
		Filename:  j.filename,
		Status:    j.status,
		Progress:  j.progress,
		Phase:     j.phase,
		Cached:    j.cached,
		Error:     j.errMsg,
		FileSize:  j.fileSize,
		CreatedAt: j.createdAt.UTC().Format(time.RFC3339),
		UpdatedAt: j.updatedAt.UTC().Format(time.RFC3339),
	}
	if forChatID > 0 {
		s.TelegramQueued = j.tgTargets[forChatID]
		s.TelegramSent = j.tgSent[forChatID]
		s.TelegramError = j.tgErrors[forChatID]
	} else {
		s.TelegramQueued = len(j.tgTargets) > 0
		s.TelegramSent = len(j.tgSent) > 0
	}
	return s
}

// Queue manages bounded, deduplicated server-side PDF rendering with progress tracking
// and optional Telegram delivery once a job completes.
type Queue struct {
	svc      *Service
	tgSender TelegramSender

	mu       sync.Mutex
	jobs     map[string]*jobEntry
	byKey    map[string]*jobEntry
	pending  chan *jobEntry
	started  bool
	workers  int
}

func NewQueue(svc *Service, workers int) *Queue {
	if workers <= 0 {
		workers = defaultWorkers
	}
	return &Queue{
		svc:     svc,
		jobs:    make(map[string]*jobEntry),
		byKey:   make(map[string]*jobEntry),
		pending: make(chan *jobEntry, defaultQueueCap),
		workers: workers,
	}
}

func (q *Queue) SetTelegramSender(fn TelegramSender) {
	q.mu.Lock()
	q.tgSender = fn
	q.mu.Unlock()
}

func (q *Queue) ensureStarted() {
	if q.started {
		return
	}
	q.started = true
	for i := 0; i < q.workers; i++ {
		go q.worker()
	}
	go q.reaper()
}

func (q *Queue) cachePath(cacheKey string) string {
	sum := sha256.Sum256([]byte(cacheKey))
	return filepath.Join(q.svc.cacheDir, hex.EncodeToString(sum[:])+".pdf")
}

func randomJobID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Enqueue creates a new job, reuses an in-flight job with the same cacheKey, or returns
// immediately with status=ready if the PDF is already cached on disk.
func (q *Queue) Enqueue(cacheKey, idBoe, fecha, title, filename string, estimatedArts int, tgChatID int64, builder JobBuilder) (JobSnapshot, error) {
	if !q.svc.Available() {
		return JobSnapshot{}, ErrUnavailable
	}

	est := 6.0 + float64(estimatedArts)*0.08
	if est < 6 {
		est = 6
	}
	if est > 90 {
		est = 90
	}

	q.mu.Lock()
	q.ensureStarted()

	// Reuse existing in-flight or ready job for same cacheKey.
	if existing, ok := q.byKey[cacheKey]; ok {
		existing.mu.Lock()
		st := existing.status
		existing.mu.Unlock()
		if st != StatusError {
			if tgChatID > 0 {
				q.attachTelegramLocked(existing, tgChatID)
			}
			snap := existing.snapshot(tgChatID)
			q.mu.Unlock()
			return snap, nil
		}
		delete(q.byKey, cacheKey)
	}

	now := time.Now().UTC()
	entry := &jobEntry{
		id:           randomJobID(),
		cacheKey:     cacheKey,
		idBoe:        idBoe,
		fecha:        fecha,
		title:        title,
		filename:     filename,
		status:       StatusQueued,
		progress:     8,
		phase:        "En cola de generación...",
		tgTargets:    make(map[int64]bool),
		tgSent:       make(map[int64]bool),
		tgErrors:     make(map[int64]string),
		createdAt:    now,
		updatedAt:    now,
		builder:      builder,
		estimatedSec: est,
	}
	if tgChatID > 0 {
		entry.tgTargets[tgChatID] = true
	}

	// Fast path: already cached on disk.
	outPath := q.cachePath(cacheKey)
	if info, err := os.Stat(outPath); err == nil && info.Size() > 0 {
		_ = os.Chtimes(outPath, now, now)
		entry.filePath = outPath
		entry.fileSize = info.Size()
		entry.status = StatusReady
		entry.progress = 100
		entry.phase = "PDF listo (desde caché)"
		entry.cached = true
		q.jobs[entry.id] = entry
		q.byKey[cacheKey] = entry
		sender := q.tgSender
		q.mu.Unlock()
		if tgChatID > 0 && sender != nil {
			go q.deliverTelegram(entry, tgChatID, sender)
		}
		return entry.snapshot(tgChatID), nil
	}

	select {
	case q.pending <- entry:
		q.jobs[entry.id] = entry
		q.byKey[cacheKey] = entry
		snap := entry.snapshot(tgChatID)
		q.mu.Unlock()
		return snap, nil
	default:
		q.mu.Unlock()
		return JobSnapshot{}, errors.New("la cola de PDFs está llena; inténtalo en unos segundos")
	}
}

func (q *Queue) attachTelegramLocked(entry *jobEntry, chatID int64) {
	entry.mu.Lock()
	alreadySent := entry.tgSent[chatID]
	alreadyQueued := entry.tgTargets[chatID]
	status := entry.status
	if !alreadySent {
		entry.tgTargets[chatID] = true
		delete(entry.tgErrors, chatID)
	}
	entry.mu.Unlock()
	if status == StatusReady && !alreadySent && !alreadyQueued && q.tgSender != nil {
		sender := q.tgSender
		go q.deliverTelegram(entry, chatID, sender)
	}
}

// Get returns the current snapshot of a job by ID.
func (q *Queue) Get(id string, forChatID int64) (JobSnapshot, bool) {
	q.mu.Lock()
	entry, ok := q.jobs[id]
	q.mu.Unlock()
	if !ok {
		return JobSnapshot{}, false
	}
	return entry.snapshot(forChatID), true
}

// FilePath returns the generated PDF path and filename if the job is ready.
func (q *Queue) FilePath(id string) (path, filename string, ok bool) {
	q.mu.Lock()
	entry, exists := q.jobs[id]
	q.mu.Unlock()
	if !exists {
		return "", "", false
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.status != StatusReady || entry.filePath == "" {
		return "", "", false
	}
	return entry.filePath, entry.filename, true
}

// RequestTelegram attaches a Telegram user chatID to an existing job (sends immediately if already ready).
func (q *Queue) RequestTelegram(id string, chatID int64) (JobSnapshot, error) {
	if chatID <= 0 {
		return JobSnapshot{}, errors.New("chat de Telegram inválido")
	}
	q.mu.Lock()
	entry, ok := q.jobs[id]
	if !ok {
		q.mu.Unlock()
		return JobSnapshot{}, errors.New("trabajo PDF no encontrado o caducado")
	}
	sender := q.tgSender
	if sender == nil {
		q.mu.Unlock()
		return JobSnapshot{}, errors.New("envío por Telegram no configurado")
	}
	entry.mu.Lock()
	status := entry.status
	alreadySent := entry.tgSent[chatID]
	entry.tgTargets[chatID] = true
	delete(entry.tgErrors, chatID)
	entry.mu.Unlock()
	snap := entry.snapshot(chatID)
	q.mu.Unlock()

	if status == StatusReady && !alreadySent {
		go q.deliverTelegram(entry, chatID, sender)
	}
	return snap, nil
}

func (q *Queue) worker() {
	for entry := range q.pending {
		q.runJob(entry)
	}
}

func (q *Queue) runJob(entry *jobEntry) {
	ctx, cancel := context.WithTimeout(context.Background(), renderTimeout)
	defer cancel()

	entry.mu.Lock()
	entry.status = StatusLoading
	entry.progress = 20
	entry.phase = "Cargando articulado y maquetando..."
	entry.updatedAt = time.Now().UTC()
	builder := entry.builder
	est := entry.estimatedSec
	cacheKey := entry.cacheKey
	entry.mu.Unlock()

	htmlDoc, filename, err := builder(ctx)
	if err != nil {
		entry.mu.Lock()
		entry.status = StatusError
		entry.errMsg = err.Error()
		entry.phase = "Error preparando la norma"
		entry.updatedAt = time.Now().UTC()
		entry.mu.Unlock()
		return
	}

	entry.mu.Lock()
	if filename != "" {
		entry.filename = filename
	}
	entry.status = StatusRendering
	entry.progress = 35
	entry.phase = "Renderizando PDF editorial A4..."
	entry.updatedAt = time.Now().UTC()
	entry.mu.Unlock()

	// Smoothly advance estimated progress while WeasyPrint renders (35% -> 92%).
	stopTick := make(chan struct{})
	start := time.Now()
	go func() {
		ticker := time.NewTicker(450 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopTick:
				return
			case <-ticker.C:
				elapsed := time.Since(start).Seconds()
				ratio := elapsed / est
				if ratio > 1 {
					ratio = 1
				}
				pct := 35 + int(ratio*57)
				if pct > 92 {
					pct = 92
				}
				entry.mu.Lock()
				if entry.status == StatusRendering && pct > entry.progress {
					entry.progress = pct
					entry.updatedAt = time.Now().UTC()
				}
				entry.mu.Unlock()
			}
		}
	}()

	pdfPath, renderErr := q.svc.RenderOrCached(ctx, cacheKey, htmlDoc)
	close(stopTick)

	if renderErr != nil {
		entry.mu.Lock()
		entry.status = StatusError
		entry.errMsg = renderErr.Error()
		entry.phase = "Error renderizando PDF"
		entry.updatedAt = time.Now().UTC()
		entry.mu.Unlock()
		return
	}

	var fsize int64
	if st, err := os.Stat(pdfPath); err == nil {
		fsize = st.Size()
	}

	q.mu.Lock()
	sender := q.tgSender
	q.mu.Unlock()

	entry.mu.Lock()
	entry.filePath = pdfPath
	entry.fileSize = fsize
	entry.status = StatusReady
	entry.progress = 100
	entry.phase = "PDF listo para descargar"
	entry.updatedAt = time.Now().UTC()
	var targets []int64
	for cid := range entry.tgTargets {
		if !entry.tgSent[cid] {
			targets = append(targets, cid)
		}
	}
	entry.mu.Unlock()

	if sender != nil {
		for _, cid := range targets {
			go q.deliverTelegram(entry, cid, sender)
		}
	}
}

func (q *Queue) deliverTelegram(entry *jobEntry, chatID int64, sender TelegramSender) {
	entry.mu.Lock()
	filePath := entry.filePath
	filename := entry.filename
	title := entry.title
	idBoe := entry.idBoe
	fecha := entry.fecha
	entry.mu.Unlock()

	if filePath == "" {
		return
	}
	caption := fmt.Sprintf("📄 <b>%s</b>\n%s", escapeBasicHTML(title), escapeBasicHTML(idBoe))
	if fecha != "" {
		caption += fmt.Sprintf(" · Máquina del Tiempo: %s", escapeBasicHTML(fecha))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	err := sender(ctx, chatID, filename, filePath, caption)

	entry.mu.Lock()
	defer entry.mu.Unlock()
	if err != nil {
		entry.tgErrors[chatID] = err.Error()
	} else {
		entry.tgSent[chatID] = true
		delete(entry.tgErrors, chatID)
	}
	entry.updatedAt = time.Now().UTC()
}

func escapeBasicHTML(s string) string {
	r := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '&':
			r = append(r, "&amp;"...)
		case '<':
			r = append(r, "&lt;"...)
		case '>':
			r = append(r, "&gt;"...)
		default:
			r = append(r, s[i])
		}
	}
	return string(r)
}

func (q *Queue) reaper() {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for range ticker.C {
		cutoff := time.Now().UTC().Add(-jobRetention)
		q.mu.Lock()
		for id, entry := range q.jobs {
			entry.mu.Lock()
			done := entry.status == StatusReady || entry.status == StatusError
			old := entry.updatedAt.Before(cutoff)
			ck := entry.cacheKey
			entry.mu.Unlock()
			if done && old {
				delete(q.jobs, id)
				if cur, ok := q.byKey[ck]; ok && cur.id == id {
					delete(q.byKey, ck)
				}
			}
		}
		q.mu.Unlock()
	}
}
